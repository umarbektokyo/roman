package wcs

import (
	"math"
	"testing"
)

func roman() TAN {
	s := 0.11 / 3600 // Roman WFI ~0.11"/px
	return TAN{CRVal: [2]float64{150.1, 2.2}, CRPix: [2]float64{511.5, 511.5}, CD: [2][2]float64{{-s, 0}, {0, s}}}
}

func TestRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		w    TAN
	}{
		{"cosmos", roman()},
		{"near pole", TAN{CRVal: [2]float64{10, 89.5}, CRPix: [2]float64{100, 100}, CD: [2][2]float64{{-1e-4, 2e-5}, {2e-5, 1e-4}}}},
		{"ra wrap", TAN{CRVal: [2]float64{359.99, -30}, CRPix: [2]float64{0, 0}, CD: [2][2]float64{{-3e-5, 0}, {0, 3e-5}}}},
	}
	for _, c := range cases {
		for _, p := range [][2]float64{{0, 0}, {1023, 0}, {500, 900}, {-200, 3000}} {
			ra, dec := c.w.PixToWorld(p[0], p[1])
			x, y, ok := c.w.WorldToPix(ra, dec)
			if !ok || math.Abs(x-p[0]) > 1e-6 || math.Abs(y-p[1]) > 1e-6 {
				t.Errorf("%s: %v -> (%f,%f) -> (%f,%f) ok=%v", c.name, p, ra, dec, x, y, ok)
			}
		}
	}
}

func TestReferencePoint(t *testing.T) {
	w := roman()
	ra, dec := w.PixToWorld(511.5, 511.5)
	if math.Abs(ra-150.1) > 1e-12 || math.Abs(dec-2.2) > 1e-12 {
		t.Fatalf("got %f %f", ra, dec)
	}
	if got := w.PixelScaleArcsec(); math.Abs(got-0.11) > 1e-9 {
		t.Fatalf("scale %f", got)
	}
}

func TestShiftScale(t *testing.T) {
	w := roman()
	ra1, dec1 := w.PixToWorld(600, 700)
	s := w.Shift(100, 200)
	ra2, dec2 := s.PixToWorld(500, 500)
	if math.Abs(ra1-ra2) > 1e-12 || math.Abs(dec1-dec2) > 1e-12 {
		t.Fatal("shift mismatch")
	}
	// binned pixel 0 (covering 0..1 at full res) centers on full-res 0.5
	b := w.Scale(2)
	ra3, dec3 := b.PixToWorld(0, 0)
	ra4, dec4 := w.PixToWorld(0.5, 0.5)
	if math.Abs(ra3-ra4) > 1e-9 || math.Abs(dec3-dec4) > 1e-9 {
		t.Fatal("scale mismatch")
	}
}

func TestFormat(t *testing.T) {
	tests := []struct {
		ra, dec  float64
		sra, sde string
	}{
		{150.1, 2.2, "10:00:24.00", "+02:12:00.0"},
		{0, -0.5, "00:00:00.00", "-00:30:00.0"},
		{359.99999999, 89.99999999, "00:00:00.00", "+90:00:00.0"},
	}
	for _, c := range tests {
		if g := FormatRA(c.ra); g != c.sra {
			t.Errorf("RA %v: %s want %s", c.ra, g, c.sra)
		}
		if g := FormatDec(c.dec); g != c.sde {
			t.Errorf("Dec %v: %s want %s", c.dec, g, c.sde)
		}
	}
}
