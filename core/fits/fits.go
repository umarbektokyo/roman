// Package fits is a minimal FITS reader: the primary header, WCS keywords,
// and one 2-D plane of an image or cube. That is all the OpenUniverse coadds
// need. Format: FITS Standard 4.0 (headers are 2880-byte blocks of 80-char
// cards; data is big-endian, NAXIS1 varies fastest).
package fits

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/umarbektokyo/roman/core/wcs"
)

// Block is the FITS record size.
const Block = 2880

// Card is one header keyword.
type Card struct{ Key, Value, Comment string }

// Header is a parsed header unit. Size is its length on disk, padding included.
type Header struct {
	Cards []Card
	Size  int64
	index map[string]int
}

// ErrNeedMore means the bytes given end before the END card.
var ErrNeedMore = errors.New("fits: header continues past the bytes given")

// ParseHeader reads cards until END. At most maxBlocks blocks are read
// (0 = no limit); on io.EOF before END it returns ErrNeedMore.
func ParseHeader(r io.Reader, maxBlocks int) (*Header, error) {
	h := &Header{index: map[string]int{}}
	br := bufio.NewReaderSize(r, Block)
	buf := make([]byte, Block)
	for n := 0; maxBlocks == 0 || n < maxBlocks; n++ {
		if _, err := io.ReadFull(br, buf); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, ErrNeedMore
			}
			return nil, err
		}
		h.Size += Block
		for i := 0; i < Block; i += 80 {
			c := parseCard(string(buf[i : i+80]))
			if c.Key == "END" {
				return h, h.check()
			}
			if c.Key == "" || c.Key == "COMMENT" || c.Key == "HISTORY" {
				continue
			}
			if _, dup := h.index[c.Key]; !dup {
				h.index[c.Key] = len(h.Cards)
			}
			h.Cards = append(h.Cards, c)
		}
	}
	return nil, ErrNeedMore
}

func (h *Header) check() error {
	if len(h.Cards) == 0 || (h.Cards[0].Key != "SIMPLE" && h.Cards[0].Key != "XTENSION") {
		return errors.New("fits: not a FITS header (first card is not SIMPLE)")
	}
	return nil
}

func parseCard(s string) Card {
	key := strings.TrimSpace(s[:8])
	if len(s) < 10 || s[8:10] != "= " {
		return Card{Key: key}
	}
	rest := s[10:]
	val, com := rest, ""
	if t := strings.TrimLeft(rest, " "); strings.HasPrefix(t, "'") {
		// string: '' is an escaped quote
		var b strings.Builder
		i := 1
		for i < len(t) {
			if t[i] == '\'' {
				if i+1 < len(t) && t[i+1] == '\'' {
					b.WriteByte('\'')
					i += 2
					continue
				}
				break
			}
			b.WriteByte(t[i])
			i++
		}
		val = "'" + strings.TrimRight(b.String(), " ")
		if j := strings.IndexByte(t[min(i+1, len(t)):], '/'); j >= 0 {
			com = strings.TrimSpace(t[i+1+j+1:])
		}
		return Card{Key: key, Value: val, Comment: com}
	}
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		val, com = rest[:j], strings.TrimSpace(rest[j+1:])
	}
	return Card{Key: key, Value: strings.TrimSpace(val), Comment: com}
}

// Has reports whether key is present.
func (h *Header) Has(key string) bool { _, ok := h.index[key]; return ok }

// String returns a string value (without quotes).
func (h *Header) String(key string) (string, bool) {
	i, ok := h.index[key]
	if !ok {
		return "", false
	}
	return strings.TrimPrefix(h.Cards[i].Value, "'"), true
}

// Float returns a numeric value (FITS allows D exponents).
func (h *Header) Float(key string) (float64, bool) {
	i, ok := h.index[key]
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(strings.ToUpper(h.Cards[i].Value), "D", "E"), 64)
	return v, err == nil
}

// Int returns an integer value.
func (h *Header) Int(key string) (int, bool) {
	f, ok := h.Float(key)
	return int(f), ok && f == math.Trunc(f)
}

// Shape returns BITPIX and the axis lengths (NAXIS1 first).
func (h *Header) Shape() (bitpix int, axes []int, err error) {
	bitpix, ok := h.Int("BITPIX")
	if !ok {
		return 0, nil, errors.New("fits: no BITPIX")
	}
	switch bitpix {
	case 8, 16, 32, 64, -32, -64:
	default:
		return 0, nil, fmt.Errorf("fits: BITPIX %d not allowed", bitpix)
	}
	n, _ := h.Int("NAXIS")
	for i := 1; i <= n; i++ {
		v, ok := h.Int(fmt.Sprintf("NAXIS%d", i))
		if !ok || v < 0 {
			return 0, nil, fmt.Errorf("fits: bad NAXIS%d", i)
		}
		axes = append(axes, v)
	}
	return bitpix, axes, nil
}

// PlaneBytes is the size of one NAXIS1×NAXIS2 plane.
func (h *Header) PlaneBytes() (int64, error) {
	bp, ax, err := h.Shape()
	if err != nil {
		return 0, err
	}
	if len(ax) < 2 {
		return 0, errors.New("fits: not an image (NAXIS < 2)")
	}
	return int64(ax[0]) * int64(ax[1]) * int64(abs(bp)/8), nil
}

// DecodePlane converts one plane's raw big-endian bytes to float32, applying
// BSCALE/BZERO and BLANK. Row 0 is the first row on disk (FITS: the bottom).
func (h *Header) DecodePlane(raw []byte) ([]float32, error) {
	bp, ax, err := h.Shape()
	if err != nil {
		return nil, err
	}
	n := ax[0] * ax[1]
	if len(raw) != n*abs(bp)/8 {
		return nil, fmt.Errorf("fits: plane is %d bytes, want %d", len(raw), n*abs(bp)/8)
	}
	scale, zero := 1.0, 0.0
	if v, ok := h.Float("BSCALE"); ok {
		scale = v
	}
	if v, ok := h.Float("BZERO"); ok {
		zero = v
	}
	blank, hasBlank := h.Int("BLANK")
	out := make([]float32, n)
	be := binary.BigEndian
	for i := range n {
		var v float64
		isInt := true
		var iv int64
		switch bp {
		case -32:
			v, isInt = float64(math.Float32frombits(be.Uint32(raw[i*4:]))), false
		case -64:
			v, isInt = math.Float64frombits(be.Uint64(raw[i*8:])), false
		case 8:
			iv = int64(raw[i])
		case 16:
			iv = int64(int16(be.Uint16(raw[i*2:])))
		case 32:
			iv = int64(int32(be.Uint32(raw[i*4:])))
		case 64:
			iv = int64(be.Uint64(raw[i*8:]))
		}
		if isInt {
			if hasBlank && iv == int64(blank) {
				out[i] = float32(math.NaN())
				continue
			}
			v = float64(iv)
		}
		out[i] = float32(zero + scale*v)
	}
	return out, nil
}

// WCS reads a celestial TAN or STG projection from CDi_j, or CDELTi with an
// optional PCi_j. Pixel coordinates are 0-based, in the file's row order.
func (h *Header) WCS() (*wcs.TAN, error) {
	t1, _ := h.String("CTYPE1")
	t2, _ := h.String("CTYPE2")
	if len(t1) < 8 || len(t2) < 8 || !strings.HasPrefix(t1, "RA--") || !strings.HasPrefix(t2, "DEC-") {
		return nil, fmt.Errorf("fits: no RA/DEC axes (CTYPE1=%q CTYPE2=%q)", t1, t2)
	}
	proj := t1[5:8]
	if proj != t2[5:8] || (proj != "TAN" && proj != "STG") {
		return nil, fmt.Errorf("fits: projection %s not supported", proj)
	}
	if lp, ok := h.Float("LONPOLE"); ok && lp != 180 {
		return nil, fmt.Errorf("fits: LONPOLE %g not supported", lp)
	}
	w := &wcs.TAN{}
	if proj == "STG" {
		w.Proj = "STG"
	}
	var ok1, ok2, ok3, ok4 bool
	w.CRVal[0], ok1 = h.Float("CRVAL1")
	w.CRVal[1], ok2 = h.Float("CRVAL2")
	w.CRPix[0], ok3 = h.Float("CRPIX1")
	w.CRPix[1], ok4 = h.Float("CRPIX2")
	if !(ok1 && ok2 && ok3 && ok4) {
		return nil, errors.New("fits: CRVAL/CRPIX missing")
	}
	w.CRPix[0]--
	w.CRPix[1]--
	if h.Has("CD1_1") {
		for i := range 2 {
			for j := range 2 {
				w.CD[i][j], _ = h.Float(fmt.Sprintf("CD%d_%d", i+1, j+1))
			}
		}
		return w, nil
	}
	c1, ok1 := h.Float("CDELT1")
	c2, ok2 := h.Float("CDELT2")
	if !ok1 || !ok2 {
		return nil, errors.New("fits: neither CD nor CDELT")
	}
	pc := [2][2]float64{{1, 0}, {0, 1}}
	for i := range 2 {
		for j := range 2 {
			if v, ok := h.Float(fmt.Sprintf("PC%d_%d", i+1, j+1)); ok {
				pc[i][j] = v
			}
		}
	}
	cd := [2]float64{c1, c2}
	for i := range 2 {
		for j := range 2 {
			w.CD[i][j] = cd[i] * pc[i][j]
		}
	}
	return w, nil
}

// FlipY turns a bottom-up FITS plane into top-down rows (in place) and
// returns the matching WCS for the flipped image.
func FlipY(pix []float32, w, h int, t *wcs.TAN) *wcs.TAN {
	row := make([]float32, w)
	for y := range h / 2 {
		a, b := pix[y*w:(y+1)*w], pix[(h-1-y)*w:(h-y)*w]
		copy(row, a)
		copy(a, b)
		copy(b, row)
	}
	if t == nil {
		return nil
	}
	f := *t
	f.CRPix[1] = float64(h-1) - f.CRPix[1]
	f.CD[0][1], f.CD[1][1] = -f.CD[0][1], -f.CD[1][1]
	return &f
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
