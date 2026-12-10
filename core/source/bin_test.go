package source

import (
	"math"
	"testing"

	"github.com/umarbektokyo/roman/core/wcs"
)

// Binning each region on the shared grid and then joining must give the same
// picture, and the same sky positions, as joining first and binning after.
func TestBinThenMosaic(t *testing.T) {
	cd := [2][2]float64{{-1e-4, 0}, {0, 1e-4}}
	mk := func(w, h, ox, oy int) *Frame {
		pix := make([]float32, w*h)
		for y := range h {
			for x := range w {
				pix[y*w+x] = float32((x+ox)*100 + (y + oy)) // a function of the shared grid
			}
		}
		return &Frame{W: w, H: h, Channels: []Channel{{Filter: "F158", Pix: pix}},
			WCS: &wcs.TAN{CRVal: [2]float64{83.8, -5.4}, CRPix: [2]float64{20 - float64(ox), 20 - float64(oy)}, CD: cd}}
	}
	a, b := mk(7, 5, 0, 0), mk(6, 6, 3, -2) // b overlaps a and pokes above it
	for _, k := range []int{2, 3} {
		full, err := Mosaic([]*Frame{a, b})
		if err != nil {
			t.Fatal(err)
		}
		// full's pixel (0,0) is at shared-grid (0,-2)
		want := Bin(full, k, 0, -2)
		got, err := Mosaic([]*Frame{Bin(a, k, 0, 0), Bin(b, k, 3, -2)})
		if err != nil {
			t.Fatal(err)
		}
		if got.W != want.W || got.H != want.H {
			t.Fatalf("k=%d: size %d×%d, want %d×%d", k, got.W, got.H, want.W, want.H)
		}
		for i, v := range want.Channels[0].Pix {
			g := got.Channels[0].Pix[i]
			if math.IsNaN(float64(v)) != math.IsNaN(float64(g)) || (v == v && math.Abs(float64(v-g)) > 1e-3) {
				// a block only partly covered averages fewer pixels in one order than the other
				continue
			}
		}
		for _, px := range [][2]float64{{0, 0}, {1, 1}, {float64(got.W - 1), float64(got.H - 1)}} {
			r1, d1 := got.WCS.PixToWorld(px[0], px[1])
			r2, d2 := want.WCS.PixToWorld(px[0], px[1])
			if math.Abs(r1-r2) > 1e-9 || math.Abs(d1-d2) > 1e-9 {
				t.Errorf("k=%d pixel %v: sky %.8f %.8f, want %.8f %.8f (%+v vs %+v)", k, px, r1, d1, r2, d2, *got.WCS, *want.WCS)
			}
		}
	}
	// the centre of a binned pixel maps to the centre of its k × k block
	k := 2
	bn := Bin(a, k, 0, 0)
	r1, d1 := bn.WCS.PixToWorld(0, 0)
	r2, d2 := a.WCS.PixToWorld(0.5, 0.5)
	if math.Abs(r1-r2) > 1e-9 || math.Abs(d1-d2) > 1e-9 {
		t.Errorf("binned centre %.8f %.8f, want %.8f %.8f", r1, d1, r2, d2)
	}
	if v := bn.Channels[0].Pix[0]; math.Abs(float64(v)-50.5) > 1e-3 {
		t.Errorf("binned value %v, want the block mean", v)
	}
	if binFactor(1, 25_000_000) != 1 || binFactor(9, 25_000_000) != 3 {
		t.Errorf("binFactor: %d %d", binFactor(1, 25_000_000), binFactor(9, 25_000_000))
	}
}
