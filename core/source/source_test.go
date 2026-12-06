package source

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/umarbektokyo/roman/core/synth"
)

func tiny() Preset {
	c := synth.DefaultConfig("nebula", 3)
	c.Cols, c.Rows, c.DetW, c.DetH, c.Gap = 2, 2, 64, 48, 8
	c.Filters = []string{"F184", "F062", "F129"} // unsorted on purpose
	return Preset{ID: "tiny", Config: c, Meta: synth.Meta{Title: "t", Date: "2026-12-07", Synthetic: true},
		Start: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)}
}

// Generate → write ASDF → read back through the adapter, and compare pixels.
func TestSyntheticRoundTrip(t *testing.T) {
	ctx := context.Background()
	pr := tiny()
	s := NewSynthetic(t.TempDir())
	s.Presets = []Preset{pr}
	want := synth.Generate(pr.Config, nil)

	regs, err := s.ListRegions(ctx, "tiny")
	if err != nil || len(regs) != 5 {
		t.Fatalf("regions before generate: %v %v", regs, err)
	}
	fr, err := s.Fetch(ctx, "tiny", "mosaic", nil2)
	if err != nil {
		t.Fatal(err)
	}
	mw, mh := pr.Config.Size()
	if fr.W != mw || fr.H != mh {
		t.Fatalf("mosaic %dx%d want %dx%d", fr.W, fr.H, mw, mh)
	}
	// channels come back in wavelength order
	order := []string{"F062", "F129", "F184"}
	src := map[string]int{"F184": 0, "F062": 1, "F129": 2}
	for ci, ch := range fr.Channels {
		if ch.Filter != order[ci] {
			t.Fatalf("channel %d is %s", ci, ch.Filter)
		}
		plane := want.Planes[src[ch.Filter]]
		for i, v := range ch.Pix {
			w := plane[i]
			hot := want.DQ[i]&synth.DQHot != 0
			switch {
			case math.IsNaN(float64(w)) || hot:
				if !math.IsNaN(float64(v)) {
					t.Fatalf("%s px %d: want NaN (gap or hot), got %v", ch.Filter, i, v)
				}
			case v != w:
				t.Fatalf("%s px %d: %v want %v", ch.Filter, i, v, w)
			}
		}
	}
	if fr.WCS == nil {
		t.Fatal("no WCS")
	}
	wantWCS := pr.Config.WCS()
	ra1, de1 := fr.WCS.PixToWorld(100, 30)
	ra2, de2 := wantWCS.PixToWorld(100, 30)
	if math.Abs(ra1-ra2) > 1e-7 || math.Abs(de1-de2) > 1e-7 {
		t.Fatalf("wcs mismatch %v,%v vs %v,%v", ra1, de1, ra2, de2)
	}

	// single detector 4 (bottom right) equals the mosaic cut-out
	d4, err := s.Fetch(ctx, "tiny", "WFI04", nil2)
	if err != nil {
		t.Fatal(err)
	}
	x0, y0 := pr.Config.DetectorOrigin(3)
	for y := range d4.H {
		for x := range d4.W {
			a := d4.Channels[1].Pix[y*d4.W+x]
			b := fr.Channels[1].Pix[(y0+y)*fr.W+x0+x]
			if a != b && !(math.IsNaN(float64(a)) && math.IsNaN(float64(b))) {
				t.Fatalf("WFI04 (%d,%d) %v vs %v", x, y, a, b)
			}
		}
	}
	ds, _ := s.ListDatasets(ctx)
	if !ds[0].Ready || !ds[0].Synthetic {
		t.Fatalf("dataset flags %+v", ds[0])
	}
}

func nil2(float64, string) {}

func TestRegistryUnknown(t *testing.T) {
	r := NewRegistry(NewSynthetic(t.TempDir()))
	if _, err := r.Fetch(context.Background(), "nope", "mosaic", nil); err == nil {
		t.Fatal("want error")
	}
	ds, err := r.ListDatasets(context.Background())
	if err != nil || len(ds) != 2 || ds[0].Date < ds[1].Date {
		t.Fatalf("datasets %v %v", ds, err)
	}
}
