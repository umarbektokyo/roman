package export

import (
	"image"
	"image/color"
	"testing"
)

func TestMountKeepsImagePixels(t *testing.T) {
	plate := image.NewRGBA(image.Rect(0, 0, 6, 8))
	for i := range plate.Pix {
		plate.Pix[i] = 255
	}
	plate.Set(0, 7, color.RGBA{0, 0, 0, 255})
	img := RGB{W: 4, H: 4, Pix: make([]float32, 48)}
	for i := range img.Pix {
		img.Pix[i] = float32(i) / 1000 // values an 8-bit plate could not hold
	}
	out, err := Mount(plate, img, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if out.W != 6 || out.H != 8 {
		t.Fatal(out.W, out.H)
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			for c := 0; c < 3; c++ {
				if got, want := out.Pix[3*((y+1)*6+x+1)+c], img.Pix[3*(y*4+x)+c]; got != want {
					t.Fatalf("(%d,%d,%d) %v != %v", x, y, c, got, want)
				}
			}
		}
	}
	if out.Pix[0] != 1 || out.Pix[3*(7*6)] != 0 {
		t.Error("plate pixels not copied")
	}
	if _, err := Mount(plate, img, 3, 1); err == nil {
		t.Error("overflow accepted")
	}
}
