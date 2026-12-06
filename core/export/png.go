// Package export writes rendered images to files with credit and metadata.
package export

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"sort"
)

// RGB is display RGB in [0,1], 3 floats per pixel, row-major.
type RGB struct {
	W, H int
	Pix  []float32
}

// PNG writes an 8- or 16-bit RGB PNG with tEXt chunks for each metadata key
// (sorted, Latin-1 only as the PNG spec requires; other runes become '?').
func PNG(w io.Writer, img RGB, bits int, meta map[string]string) error {
	var im image.Image
	q := func(v float32, maxv float64) float64 {
		return math.Round(math.Min(math.Max(float64(v), 0), 1) * maxv)
	}
	if bits == 16 {
		m := image.NewNRGBA64(image.Rect(0, 0, img.W, img.H))
		for i := range img.W * img.H {
			m.SetNRGBA64(i%img.W, i/img.W, color.NRGBA64{
				uint16(q(img.Pix[3*i], 65535)), uint16(q(img.Pix[3*i+1], 65535)), uint16(q(img.Pix[3*i+2], 65535)), 65535})
		}
		im = m
	} else {
		m := image.NewNRGBA(image.Rect(0, 0, img.W, img.H))
		for i := range img.W * img.H {
			o := 4 * i
			m.Pix[o] = uint8(q(img.Pix[3*i], 255))
			m.Pix[o+1] = uint8(q(img.Pix[3*i+1], 255))
			m.Pix[o+2] = uint8(q(img.Pix[3*i+2], 255))
			m.Pix[o+3] = 255
		}
		im = m
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, im); err != nil {
		return err
	}
	b := buf.Bytes()
	// splice tEXt chunks right after IHDR (8-byte signature + 25-byte IHDR chunk)
	const after = 8 + 25
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var chunks bytes.Buffer
	for _, k := range keys {
		writeChunk(&chunks, "tEXt", append(append(latin1(k), 0), latin1(meta[k])...))
	}
	if _, err := w.Write(b[:after]); err != nil {
		return err
	}
	if _, err := w.Write(chunks.Bytes()); err != nil {
		return err
	}
	_, err := w.Write(b[after:])
	return err
}

func latin1(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 255 || r == 0 {
			r = '?'
		}
		out = append(out, byte(r))
	}
	return out
}

func writeChunk(w *bytes.Buffer, typ string, data []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(data)))
	w.Write(n[:])
	crc := crc32.NewIEEE()
	crc.Write([]byte(typ))
	crc.Write(data)
	w.WriteString(typ)
	w.Write(data)
	binary.BigEndian.PutUint32(n[:], crc.Sum32())
	w.Write(n[:])
}

// ReadText returns the tEXt chunks of a PNG (used by tests and to read a
// recipe back out of an exported image).
func ReadText(b []byte) map[string]string {
	out := map[string]string{}
	for o := 8; o+8 <= len(b); {
		n := int(binary.BigEndian.Uint32(b[o:]))
		typ := string(b[o+4 : o+8])
		if o+12+n > len(b) {
			break
		}
		if typ == "tEXt" {
			d := b[o+8 : o+8+n]
			if i := bytes.IndexByte(d, 0); i > 0 {
				out[string(d[:i])] = string(d[i+1:])
			}
		}
		o += 12 + n
	}
	return out
}
