package export

import (
	"bytes"
	"image/png"
	"math/rand/v2"
	"testing"
)

// A streamed PNG decodes to the same pixels and metadata as PNG writes.
func TestPNGStream(t *testing.T) {
	const W, H = 37, 23
	img := RGB{W: W, H: H, Pix: make([]float32, 3*W*H)}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = r.Float32()*1.2 - 0.1
	}
	meta := map[string]string{"Credit": "NASA, STScI", "Title": "t"}
	var want, got bytes.Buffer
	if err := PNG(&want, img, 8, meta); err != nil {
		t.Fatal(err)
	}
	s, err := NewPNGStream(&got, W, H, meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Rows(img.Pix[:3*W*10]); err != nil {
		t.Fatal(err)
	}
	b8 := make([]byte, 3*W*(H-10))
	for i := range b8 {
		b8[i] = Quantize8(img.Pix[3*W*10+i])
	}
	if err := s.Rows8(b8); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := png.Decode(bytes.NewReader(want.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	b, err := png.Decode(bytes.NewReader(got.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	for y := range H {
		for x := range W {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 {
				t.Fatalf("(%d,%d) differs", x, y)
			}
		}
	}
	if m := ReadText(got.Bytes()); m["Credit"] != "NASA, STScI" || m["Title"] != "t" {
		t.Fatalf("metadata %v", m)
	}
	var short bytes.Buffer
	s, _ = NewPNGStream(&short, W, H, nil)
	s.Rows(img.Pix[:3*W])
	if s.Close() == nil {
		t.Fatal("closed with rows missing")
	}
}
