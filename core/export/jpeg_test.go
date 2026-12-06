package export

import (
	"bytes"
	"image/jpeg"
	"math"
	"testing"
)

func TestFitAndJPEG(t *testing.T) {
	img := RGB{W: 400, H: 100, Pix: make([]float32, 3*400*100)}
	for i := range 400 * 100 {
		if (i%400)%2 == 0 { // alternating columns 0/1 average to 0.5
			img.Pix[3*i], img.Pix[3*i+1], img.Pix[3*i+2] = 1, 1, 1
		}
	}
	small := Fit(img, 100)
	if small.W != 100 || small.H != 25 {
		t.Fatalf("size %dx%d", small.W, small.H)
	}
	for _, v := range small.Pix {
		if math.Abs(float64(v)-0.5) > 1e-6 {
			t.Fatalf("area average %g", v)
		}
	}
	if same := Fit(small, 500); same.W != 100 {
		t.Fatal("upscaled")
	}
	var b bytes.Buffer
	if err := JPEG(&b, small, 90); err != nil {
		t.Fatal(err)
	}
	m, err := jpeg.Decode(&b)
	if err != nil || m.Bounds().Dx() != 100 {
		t.Fatal(err)
	}
	r, _, _, _ := m.At(50, 10).RGBA()
	if d := math.Abs(float64(r>>8) - 128); d > 3 {
		t.Errorf("grey %d", r>>8)
	}
}
