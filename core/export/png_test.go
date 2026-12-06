package export

import (
	"bytes"
	"image/png"
	"testing"
)

func TestPNG16WithText(t *testing.T) {
	img := RGB{W: 2, H: 1, Pix: []float32{0, 0.5, 1, 2, -1, 0.25}}
	var b bytes.Buffer
	meta := map[string]string{"Credit": "NASA, STScI", "Comment": "Synthetic — not real"}
	if err := PNG(&b, img, 16, meta); err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(b.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	r, g, bl, _ := im.At(0, 0).RGBA()
	if r != 0 || g != 32768 || bl != 65535 {
		t.Fatalf("px0 %d %d %d", r, g, bl)
	}
	r, g, _, _ = im.At(1, 0).RGBA()
	if r != 65535 || g != 0 {
		t.Fatalf("clamp %d %d", r, g)
	}
	txt := ReadText(b.Bytes())
	if txt["Credit"] != "NASA, STScI" || txt["Comment"] != "Synthetic ? not real" {
		t.Fatalf("text %q", txt)
	}
}
