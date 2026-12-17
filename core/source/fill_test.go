package source

import (
	"math"
	"testing"
)

func TestFillHolesAndCrop(t *testing.T) {
	const w, h = 40, 30
	nan := float32(math.NaN())
	pix := make([]float32, w*h)
	for i := range pix {
		pix[i] = 1
	}
	for y := range h { // a coverage gap on the left: stays empty
		for x := range 10 {
			pix[y*w+x] = nan
		}
	}
	pix[15*w+20], pix[15*w+21] = 9, nan // star with an empty core
	pix[14*w+21], pix[16*w+21], pix[15*w+22] = 5, 5, 5
	if n := FillHoles(pix, w, h, 100); n != 1 {
		t.Fatalf("filled %d, want 1", n)
	}
	if pix[15*w+21] != 9 {
		t.Errorf("core = %v, want the rim's brightest (9)", pix[15*w+21])
	}
	if !math.IsNaN(float64(pix[5*w+3])) {
		t.Error("coverage gap was filled")
	}
	fr := &Frame{W: w, H: h, Channels: []Channel{{Pix: pix}}}
	if !CropToData(fr) || fr.W != 30+8 || fr.H != h {
		t.Errorf("crop to %d×%d, want %d×%d", fr.W, fr.H, 38, h)
	}
}

func TestDropNegative(t *testing.T) {
	pix := make([]float32, 10000)
	for i := range pix {
		pix[i] = 100 + float32(i%7) // sky with a little noise
	}
	pix[500], pix[501] = -5e6, 90 // an artifact, and a normal low pixel
	if n := DropNegative(pix, 20); n != 1 || pix[500] == pix[500] || pix[501] != 90 {
		t.Errorf("dropped %d, artifact %v, low pixel %v", n, pix[500], pix[501])
	}
}

// A band one filter did not cover is a real gap: FillCovered leaves it, and
// still fills a small core inside the other filters' coverage.
func TestFillCoveredLeavesBands(t *testing.T) {
	const w, h = 300, 200
	fr := &Frame{W: w, H: h}
	for range 3 {
		pix := make([]float32, w*h)
		for i := range pix {
			pix[i] = 5
		}
		fr.Channels = append(fr.Channels, Channel{Pix: pix})
	}
	nan := float32(math.NaN())
	b := fr.Channels[0].Pix
	for y := range h {
		for x := 200; x < w; x++ {
			b[y*w+x] = nan // a 100 px band
		}
	}
	for y := 50; y < 56; y++ {
		for x := 50; x < 56; x++ {
			b[y*w+x] = nan // a small core
		}
	}
	FillCovered(fr)
	if v := b[53*w+53]; v != 5 {
		t.Errorf("core %v, want filled with 5", v)
	}
	if v := b[100*w+250]; v == v {
		t.Errorf("band filled with %v, want left empty", v)
	}
}
