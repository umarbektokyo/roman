package fits

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

// header builds a header from "KEY = value" pairs, padded to blocks.
func header(cards ...string) []byte {
	var b strings.Builder
	for _, c := range cards {
		k, v, _ := strings.Cut(c, "=")
		fmt.Fprintf(&b, "%-8s= %-70s", strings.TrimSpace(k), strings.TrimSpace(v))
	}
	fmt.Fprintf(&b, "%-80s", "END")
	for b.Len()%Block != 0 {
		b.WriteByte(' ')
	}
	return []byte(b.String())
}

func TestRealHeader(t *testing.T) {
	// first 2 blocks of an OpenUniverse 2024 coadd (prod_H_12_12_map.fits)
	raw, err := os.ReadFile("testdata/ou_prod_H_12_12_head.fits")
	if err != nil {
		t.Fatal(err)
	}
	h, err := ParseHeader(bytes.NewReader(raw), 0)
	if err != nil {
		t.Fatal(err)
	}
	bp, ax, err := h.Shape()
	if err != nil || bp != -32 || fmt.Sprint(ax) != "[2688 2688 15 1]" {
		t.Fatalf("shape %d %v %v", bp, ax, err)
	}
	if h.Size != Block {
		t.Fatalf("header size %d", h.Size)
	}
	w, err := h.WCS()
	if err != nil || w.Proj != "STG" || w.CRPix[0] != 15423.5 || w.CRVal[1] != -44.1 || w.CD[0][0] >= 0 {
		t.Fatalf("wcs %+v %v", w, err)
	}
	if pb, _ := h.PlaneBytes(); pb != 2688*2688*4 {
		t.Fatalf("plane bytes %d", pb)
	}
	// the first data block decodes to finite, modest numbers (a sky image)
	sub := *h
	sub.Cards = append([]Card(nil), h.Cards...)
	sub.index = map[string]int{}
	for i, c := range sub.Cards {
		sub.index[c.Key] = i
	}
	sub.Cards[sub.index["NAXIS1"]].Value = "720"
	sub.Cards[sub.index["NAXIS2"]].Value = "1"
	px, err := sub.DecodePlane(raw[Block : Block+720*4])
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range px {
		if math.IsNaN(float64(v)) || math.Abs(float64(v)) > 1e5 {
			t.Fatalf("pixel %d = %g", i, v)
		}
	}
}

func TestDecode(t *testing.T) {
	cases := []struct {
		name  string
		cards []string
		data  []byte
		want  []float32
	}{
		{"int16 scaled", []string{"SIMPLE = T", "BITPIX = 16", "NAXIS = 2", "NAXIS1 = 2", "NAXIS2 = 1", "BZERO = 32768", "BSCALE = 0.5D0", "BLANK = -1"},
			be(int16(-32768), int16(-1)), []float32{16384, float32(math.NaN())}},
		{"float64", []string{"SIMPLE = T", "BITPIX = -64", "NAXIS = 2", "NAXIS1 = 1", "NAXIS2 = 2"},
			be(1.5, -2.25), []float32{1.5, -2.25}},
		{"uint8", []string{"SIMPLE = T", "BITPIX = 8", "NAXIS = 2", "NAXIS1 = 2", "NAXIS2 = 1"},
			[]byte{0, 255}, []float32{0, 255}},
	}
	for _, c := range cases {
		h, err := ParseHeader(bytes.NewReader(header(c.cards...)), 0)
		if err != nil {
			t.Fatal(c.name, err)
		}
		got, err := h.DecodePlane(c.data)
		if err != nil {
			t.Fatal(c.name, err)
		}
		for i := range c.want {
			if got[i] != c.want[i] && !(math.IsNaN(float64(got[i])) && math.IsNaN(float64(c.want[i]))) {
				t.Errorf("%s: [%d] = %g want %g", c.name, i, got[i], c.want[i])
			}
		}
	}
}

func TestHeaderErrors(t *testing.T) {
	if _, err := ParseHeader(bytes.NewReader(header("SIMPLE = T")[:Block-80]), 0); err != ErrNeedMore {
		t.Errorf("truncated: %v", err)
	}
	if _, err := ParseHeader(bytes.NewReader(header("FOO = 1")), 0); err == nil {
		t.Error("not FITS accepted")
	}
	h, _ := ParseHeader(bytes.NewReader(header("SIMPLE = T", "BITPIX = 12", "NAXIS = 0")), 0)
	if _, _, err := h.Shape(); err == nil {
		t.Error("BITPIX 12 accepted")
	}
	h, _ = ParseHeader(bytes.NewReader(header("SIMPLE = T", "CTYPE1 = 'RA---SIN'", "CTYPE2 = 'DEC--SIN'")), 0)
	if _, err := h.WCS(); err == nil {
		t.Error("SIN accepted")
	}
	h, _ = ParseHeader(bytes.NewReader(header("SIMPLE = T", "OBJECT = 'it''s / here' / comment")), 0)
	if s, _ := h.String("OBJECT"); s != "it's / here" {
		t.Errorf("string %q", s)
	}
}

func TestFlipY(t *testing.T) {
	px := []float32{1, 2, 3, 4, 5, 6} // 2 wide, 3 tall, bottom row first
	h, _ := ParseHeader(bytes.NewReader(header("SIMPLE = T", "CTYPE1 = 'RA---TAN'", "CTYPE2 = 'DEC--TAN'",
		"CRVAL1 = 10", "CRVAL2 = 20", "CRPIX1 = 1", "CRPIX2 = 1", "CDELT1 = -0.001", "CDELT2 = 0.001")), 0)
	w, err := h.WCS()
	if err != nil {
		t.Fatal(err)
	}
	ra0, dec0 := w.PixToWorld(1, 2) // top-right pixel, file order
	f := FlipY(px, 2, 3, w)
	if fmt.Sprint(px) != "[5 6 3 4 1 2]" {
		t.Fatalf("flip %v", px)
	}
	ra1, dec1 := f.PixToWorld(1, 0) // same pixel, now row 0
	if math.Abs(ra0-ra1) > 1e-12 || math.Abs(dec0-dec1) > 1e-12 {
		t.Errorf("wcs after flip %f %f vs %f %f", ra1, dec1, ra0, dec0)
	}
}

func be(vs ...any) []byte {
	var b bytes.Buffer
	for _, v := range vs {
		binary.Write(&b, binary.BigEndian, v)
	}
	return b.Bytes()
}
