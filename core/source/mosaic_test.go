package source

import (
	"math"
	"testing"

	"github.com/umarbektokyo/roman/core/wcs"
)

func TestMosaicJoinsByWCS(t *testing.T) {
	mk := func(id string, crpixX float64, v float32) *Frame {
		w := &wcs.TAN{CRVal: [2]float64{10, -40}, CRPix: [2]float64{crpixX, 50}, CD: [2][2]float64{{-1e-5, 0}, {0, 1e-5}}}
		pix := make([]float32, 4*3)
		for i := range pix {
			pix[i] = v
		}
		pix[0] = float32(math.NaN())
		return &Frame{W: 4, H: 3, WCS: w, Region: Region{ID: id, Name: id}, Channels: []Channel{{Filter: "F158", Pix: pix}}}
	}
	// b sits 3 px to the right of a: one column of overlap
	out, err := Mosaic([]*Frame{mk("a", 100, 1), mk("b", 97, 3)})
	if err != nil {
		t.Fatal(err)
	}
	if out.W != 7 || out.H != 3 || out.Region.ID != "a+b" {
		t.Fatalf("%d×%d %s", out.W, out.H, out.Region.ID)
	}
	px := out.Channels[0].Pix
	// row 0, x 3: b's pixel there is NaN, so a's value stands; row 1 averages
	if !math.IsNaN(float64(px[0])) || px[1] != 1 || px[3] != 1 || px[6] != 3 || px[7+3] != 2 {
		t.Errorf("rows: %v", px[:14])
	}
	// the joined WCS puts a's pixels where they were
	ra, dec := out.WCS.PixToWorld(1, 1)
	ra0, dec0 := mk("a", 100, 1).WCS.PixToWorld(1, 1)
	if math.Abs(ra-ra0) > 1e-12 || math.Abs(dec-dec0) > 1e-12 {
		t.Error("WCS moved")
	}
	c := mk("c", 97, 3)
	c.WCS.CRVal[0] = 11
	if _, err := Mosaic([]*Frame{mk("a", 100, 1), c}); err == nil {
		t.Error("different projection accepted")
	}
}
