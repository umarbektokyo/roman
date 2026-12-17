package source

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/umarbektokyo/roman/core/wcs"
)

// fakeWhole writes a 2 × 2 block of overlapping sky cells (one visit per
// filter, 3 filters) into a MAST cache, as if they had been opened before,
// so the whole-program builder needs no network. Pixel values are a function
// of the position on the shared projection grid: overlaps agree.
func fakeWhole(t *testing.T, n int) (*MAST, mastProgram, *mastIndex, func(x, y float64) float32) {
	t.Helper()
	const step = 90 // cells overlap by n - step px
	sky := func(x, y float64) float32 { return float32(10 + 0.01*x + 0.02*y) }
	var rows []string
	type cell struct {
		id     string
		cx, cy int
	}
	var cells []cell
	for cy := range 2 {
		for cx := range 2 {
			id := fmt.Sprintf("249p38x%dy%d", 10+cx, 20+cy)
			cells = append(cells, cell{id, cx, cy})
			ra, dec := 250.0+0.001*float64(cx), 36.0+0.001*float64(cy)
			for _, f := range []string{"f087", "f146", "f213"} {
				rows = append(rows, fmt.Sprintf(`{"obs_id":"r01055_p_v01_%s_%s","filters":%q,"t_min":61300,"t_exptime":300,"s_region":"POLYGON %v %v %v %v %v %v %v %v","calib_level":3}`,
					id, f, strings.ToUpper(f), ra, dec, ra+0.001, dec, ra+0.001, dec+0.001, ra, dec+0.001))
			}
		}
	}
	ix, err := parseMASTIndex([]byte(`{"status":"COMPLETE","data":[` + strings.Join(rows, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	m := &MAST{Root: t.TempDir()}
	os.MkdirAll(filepath.Join(m.Root, "cells"), 0o755)
	for _, ce := range cells {
		c := ix.byID[ce.id]
		// pixel (x, y) of this cell sits at grid (x + step·cx, y + step·cy)
		g := cellGeom{W: n, H: n, WCS: &wcs.TAN{CRVal: [2]float64{250, 36}, CD: [2][2]float64{{-1e-5, 0}, {0, 1e-5}},
			CRPix: [2]float64{1000 - float64(step*ce.cx), 1000 - float64(step*ce.cy)}}}
		for _, f := range c.Filters {
			pix := make([]float32, n*n)
			for y := range n {
				for x := range n {
					pix[y*n+x] = sky(float64(x+step*ce.cx), float64(y+step*ce.cy))
				}
			}
			base := m.visitBase(c.ByFilt[f])
			if err := savePlane(base, pix); err != nil {
				t.Fatal(err)
			}
			mj, _ := json.Marshal(g)
			os.WriteFile(base+".json", mj, 0o644)
		}
	}
	prog := mastProgram{ID: "roman-m13", Proposal: "1055", Title: "M13"}
	m.wholeIDs = []string{prog.ID}
	return m, prog, ix, sky
}

func TestWholeProgram(t *testing.T) {
	const n = 120
	m, prog, ix, sky := fakeWhole(t, n)
	cells, filters := wholePick(ix)
	if len(cells) != 4 || len(filters) != 3 {
		t.Fatalf("whole set %d cells, want 4", len(cells))
	}
	if _, ok := m.wholeRegion(prog, ix); ok {
		t.Fatal("listed before any cell is built")
	}
	k := 4 // as if the program were large
	dir := m.wholeDir(prog.Proposal, k)
	os.MkdirAll(dir, 0o755)
	for _, c := range cells[:3] {
		m.dl = make(chan struct{}, 1)
		if err := m.wholeCell(context.Background(), c, filters, k, dir); err != nil {
			t.Fatal(err)
		}
	}
	// the full-resolution visits it read from the cache are still there
	if !m.cached(cells[0]) {
		t.Fatal("building removed a cached cell")
	}
	fr, err := m.fetchWholeK(prog, ix, wholePrefix+prog.Proposal, k, func(float64, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if !fr.Pending || fr.FullRes == nil || fr.FullRes.K != k || len(fr.FullRes.Regions) != 3 {
		t.Fatalf("pending %v, fullres %+v; want pending, K %d, 3 regions", fr.Pending, fr.FullRes, k)
	}
	if len(fr.Channels) != 3 || fr.Region.ID != "all-1055" || !strings.Contains(fr.Region.Name, "3 of 4") {
		t.Fatalf("%d channels, region %+v", len(fr.Channels), fr.Region)
	}
	// every joined pixel is the mean of its k × k block on the shared grid
	X0 := 1000 - fr.WCS.CRPix[0]*float64(k) - float64(k-1)/2 // grid x of the frame's full-res pixel 0
	Y0 := 1000 - fr.WCS.CRPix[1]*float64(k) - float64(k-1)/2
	checked := 0
	for y := 2; y < fr.H-2; y += 3 {
		for x := 2; x < fr.W-2; x += 3 {
			v := fr.Channels[1].Pix[y*fr.W+x]
			if v != v {
				continue
			}
			want := sky(X0+float64(x*k)+float64(k-1)/2, Y0+float64(y*k)+float64(k-1)/2)
			if math.Abs(float64(v-want)) > 0.02 {
				t.Fatalf("(%d,%d) = %v, want %v", x, y, v, want)
			}
			checked++
		}
	}
	if checked < 100 {
		t.Fatalf("only %d pixels checked", checked)
	}
	// the browser's description of the cells: full-res placement and files
	for _, c := range cells[:3] {
		for _, f := range c.Filters {
			m.refs.Store(c.ByFilt[f].ObsID+"_coadd.asdf", RemoteRef{URL: "https://example.test/" + c.ID + f, Size: 7})
		}
	}
	fc, err := m.fullResCells(context.Background(), ix, dir, fr.FullRes.Regions, filters)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range fc {
		if c.W != n || c.H != n || len(c.Files) != 3 || c.Files["F146"].Size != 7 {
			t.Fatalf("cell %+v", c)
		}
	}
}

// The whole mosaic keeps the filters nearly every cell has, and leaves out
// the cells that miss one (M13: all 8 filters cover only 58 of 120 cells).
func TestWholePick(t *testing.T) {
	var rows []string
	for i := range 20 {
		fs := []string{"f087", "f146", "f213"}
		if i < 10 {
			fs = append(fs, "f062") // half the cells: not worth a gap in the other half
		}
		if i == 0 {
			fs = []string{"f087", "f146", "f062"} // one cell misses f213: left out
		}
		for _, f := range fs {
			rows = append(rows, fmt.Sprintf(`{"obs_id":"r01055_p_v01_249p38x%dy1_%s","filters":%q,"t_min":61300,"t_exptime":300,"s_region":"POLYGON 250 36 250.001 36 250.001 36.001 250 36.001","calib_level":3}`, i, f, strings.ToUpper(f)))
		}
	}
	ix, err := parseMASTIndex([]byte(`{"status":"COMPLETE","data":[` + strings.Join(rows, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	cells, filters := wholePick(ix)
	if strings.Join(filters, " ") != "F087 F146 F213" || len(cells) != 19 {
		t.Fatalf("filters %v, %d cells; want F087 F146 F213 and 19 cells", filters, len(cells))
	}
}

// A cell whose sky is brighter (another visit) is matched to the cells built
// before it, and the offset is kept for the browser's full-resolution export.
func TestWholeMatchesSky(t *testing.T) {
	const n = 120
	m, prog, ix, _ := fakeWhole(t, n)
	cells, filters := wholePick(ix)
	last := cells[len(cells)-1]
	for _, f := range filters { // the last cell built: 3 brighter in every filter
		base := m.visitBase(last.ByFilt[f])
		pix, _ := loadPlane(base, n*n)
		for i := range pix {
			pix[i] += 3
		}
		savePlane(base, pix)
	}
	const k = 4
	dir := m.wholeDir(prog.Proposal, k)
	os.MkdirAll(dir, 0o755)
	for _, c := range cells {
		if err := m.wholeCell(context.Background(), c, filters, k, dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range filters {
		if o := m.wholeOffset(cells[0], dir)[f]; o != 0 {
			t.Errorf("first cell %s offset %v, want none", f, o)
		}
		if o := m.wholeOffset(last, dir)[f]; math.Abs(o-3) > 0.05 {
			t.Errorf("bright cell %s offset %v, want 3", f, o)
		}
	}
	fr, err := m.fetchWholeK(prog, ix, wholePrefix+prog.Proposal, k, func(float64, string) {})
	if err != nil {
		t.Fatal(err)
	}
	// no step left between the cells: the joined sky is the smooth gradient
	pix := fr.Channels[0].Pix
	worst := 0.0
	for y := 1; y < fr.H-1; y++ {
		for x := 1; x < fr.W-1; x++ {
			a, b := pix[y*fr.W+x], pix[y*fr.W+x+1]
			if a == a && b == b {
				worst = max(worst, math.Abs(float64(b-a)))
			}
		}
	}
	if worst > 0.2 {
		t.Fatalf("a step of %v between neighbouring pixels", worst)
	}
}
