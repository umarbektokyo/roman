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

// Visits already on disk stack into one plane: sky levels matched, weighted
// by exposure, gaps of one visit filled by another, a visit on another grid
// left out, and the visit files replaced by the stack.
func TestStackVisits(t *testing.T) {
	const n = 64
	m := &MAST{Root: t.TempDir(), MaxVisits: 4}
	grid := &wcs.TAN{CRVal: [2]float64{83.8, -5.4}, CRPix: [2]float64{-100, 200}, CD: [2][2]float64{{-1e-5, 0}, {0, 1e-5}}}
	other := *grid
	other.CRPix[0] += 7
	nan := float32(math.NaN())
	mk := func(sky float32, star float32, gapLeft bool) []float32 {
		pix := make([]float32, n*n)
		for i := range pix {
			pix[i] = sky + float32((i*7919)%11)/5 - 1 // noise of about 0.6 around the sky
		}
		pix[10*n+10] = sky + star
		if gapLeft {
			for y := range n {
				for x := range n / 4 {
					pix[y*n+x] = nan
				}
			}
		}
		pix[20*n+20] = -1e6 // saturated-star artifact
		return pix
	}
	type visit struct {
		id     string
		exp    float64
		pix    []float32
		grid   *wcs.TAN
		expect bool
	}
	v1, v2 := mk(100, 50, true), mk(110, 50, false) // v2: sky 10 brighter
	v1[10*n+40], v2[10*n+40] = 100+200, 110+60      // one star, dithered differently
	for y := 40; y < 60; y++ {
		v1[y*n+50] += 30 // a trail in the first visit only
		v2[y*n+30] += 30 // and one in the second only
	}
	vs := []visit{
		{"r1_p_v1_083m06x1y1_f062", 300, v1, grid, true},
		{"r1_p_v2_083m06x1y1_f062", 900, v2, grid, true},
		{"r1_p_v3_083m06x1y1_f062", 300, mk(100, 50, false), &other, false},
	}
	c := &mastCell{ID: "083m06x1y1", Filters: []string{"F062"}, ByFilt: map[string]mastObs{}, Visits: map[string][]mastObs{}}
	os.MkdirAll(filepath.Join(m.Root, "cells"), 0o755)
	for _, v := range vs {
		o := mastObs{ObsID: v.id, ExpTime: v.exp}
		c.Visits["F062"] = append(c.Visits["F062"], o)
		base := m.visitBase(o)
		if err := savePlane(base, v.pix); err != nil {
			t.Fatal(err)
		}
		g, _ := json.Marshal(cellGeom{W: n, H: n, WCS: v.grid})
		os.WriteFile(base+".json", g, 0o644)
	}
	c.ByFilt["F062"] = c.Visits["F062"][1]
	if !m.cached(c) || m.complete(c) {
		t.Fatal("longest visit on disk: cached, but not yet complete")
	}
	if _, _, used, err := m.filterPlane(context.Background(), c, "F062", func(float64, string) {}); err != nil || used != 1 {
		t.Fatalf("before stacking, the longest visit opens: %d visits, %v", used, err)
	}
	ch, sm0, err := m.stack(context.Background(), c, "F062", func(float64, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(sm0.Visits) != 2 || sm0.W != n {
		t.Fatalf("used %d visits, %d px wide", len(sm0.Visits), sm0.W)
	}
	if _, _, used, _ := m.filterPlane(context.Background(), c, "F062", func(float64, string) {}); used != 2 {
		t.Fatalf("after stacking, the stack opens: %d visits", used)
	}
	at := func(x, y int) float32 { return ch.Pix[y*n+x] }
	// right half: both visits, the second shifted down to the first's sky
	// the same noise pattern in both visits, so a matched sky gives it back
	if i := 30*n + 40; math.Abs(float64(at(40, 30)-(100+float32((i*7919)%11)/5-1))) > 0.15 {
		t.Errorf("sky %v, want about 100 (sky levels matched)", at(40, 30))
	}
	if v := at(10, 10); v == v {
		// x=10 lies in visit 1's gap: only visit 2 there
		if math.Abs(float64(v-150)) > 0.2 { // the star pixel carries no noise
			t.Errorf("star in a one-visit area %v, want 150", v)
		}
	}
	if v := at(5, 40); v != v {
		t.Error("visit 1's gap should be filled by visit 2")
	}
	if v := at(20, 20); v == v {
		t.Errorf("artifact survived stacking: %v", v)
	}
	// a star bright in both visits but very different (dithering) is
	// averaged: (300·(100+200) + 900·(100+60)) / 1200 = 195
	if v := at(40, 10); math.Abs(float64(v-195)) > 0.5 {
		t.Errorf("star bright in both visits: %v, want the weighted mean 195", v)
	}
	// trails: one in the second visit (left out), one in the first (replaced)
	for _, x := range []int{30, 50} {
		if v, want := at(x, 50), 100+float32(((50*n+x)*7919)%11)/5-1; math.Abs(float64(v-want)) > 0.3 {
			t.Errorf("trail at x=%d came through: %v, sky there %v", x, v, want)
		}
	}
	// visit files replaced by the stack
	for _, v := range vs[:2] {
		if hasPlane(m.visitBase(mastObs{ObsID: v.id})) {
			t.Errorf("%s should be gone", v.id)
		}
	}
	if !m.complete(c) || !m.cached(c) {
		t.Fatal("stack should make the cell complete")
	}
	_, sm, ok := m.loadStack(c, "F062")
	if !ok || len(sm.Visits) != 2 || sm.ExpTime != 1200 {
		t.Fatalf("stack meta %+v %v", sm, ok)
	}
	if note := stackNote([]string{"F062", "F146"}, []int{2, 1}); !strings.Contains(note, "F062 2, F146 1") {
		t.Fatal(note)
	}
}

// Weighted by exposure: a 3× longer visit counts 3×.
func TestStackWeights(t *testing.T) {
	ws := maskWeights([]float32{300, 900})
	if ws[1] != 300 || ws[2] != 900 || ws[3] != 1200 {
		t.Fatal(ws[:4])
	}
}

func TestVisitsChoice(t *testing.T) {
	m := &MAST{MaxVisits: 2}
	c := &mastCell{Visits: map[string][]mastObs{"F062": {{ObsID: "a", ExpTime: 900}, {ObsID: "b", ExpTime: 300}, {ObsID: "c", ExpTime: 0}, {ObsID: "d", ExpTime: 100}}}}
	if vs := m.visits(c, "F062"); len(vs) != 2 || vs[0].ObsID != "a" || vs[1].ObsID != "b" {
		t.Fatal(vs)
	}
	c.Visits["F087"] = []mastObs{{ObsID: "z", ExpTime: 0}}
	if vs := m.visits(c, "F087"); len(vs) != 1 || m.stacks(c, "F087") {
		t.Fatal("a lone zero-exposure visit is still the plane")
	}
}

// A visit whose sky differs by a gradient is matched block by block: the
// stack's sky is flat, and no sky pixel is left out.
func TestStackGradient(t *testing.T) {
	const n = 512
	m := &MAST{Root: t.TempDir(), MaxVisits: 4}
	grid := &wcs.TAN{CRVal: [2]float64{83.8, -5.4}, CD: [2][2]float64{{-1e-5, 0}, {0, 1e-5}}}
	c := &mastCell{ID: "083m06x2y2", Filters: []string{"F146"}, ByFilt: map[string]mastObs{}, Visits: map[string][]mastObs{}}
	for k, exp := range []float64{900, 300} {
		pix := make([]float32, n*n)
		for i := range pix {
			x := i % n
			pix[i] = 50 + float32((i*7919+k*31)%11)/5 - 1 // noise
			if k == 1 {
				pix[i] += 5 + 0.04*float32(x) // 5 to 25 brighter, left to right
			}
		}
		o := mastObs{ObsID: fmt.Sprintf("r1_p_v%d_083m06x2y2_f146", k), ExpTime: exp}
		c.Visits["F146"] = append(c.Visits["F146"], o)
		savePlane(m.visitBase(o), pix)
		g, _ := json.Marshal(cellGeom{W: n, H: n, WCS: grid})
		os.WriteFile(m.visitBase(o)+".json", g, 0o644)
	}
	c.ByFilt["F146"] = c.Visits["F146"][0]
	ch, _, err := m.stack(context.Background(), c, "F146", func(float64, string) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []int{10, 256, 500} {
		var sum float64
		for y := 200; y < 300; y++ {
			sum += float64(ch.Pix[y*n+x])
		}
		if mean := sum / 100; math.Abs(mean-50) > 0.5 {
			t.Errorf("sky at x=%d is %.2f, want 50 (gradient not matched)", x, mean)
		}
	}
}

// Among visits of equal exposure, the first MAST lists stays the longest one
// (what earlier versions cached), so cached cells keep opening at once.
func TestLongestVisitTieKeepsListOrder(t *testing.T) {
	row := func(id string, exp, tmin float64) string {
		return fmt.Sprintf(`{"obs_id":%q,"obs_title":"WFI_IMAGING","filters":"F062","t_min":%v,"t_exptime":%v,"s_region":"POLYGON 1 1 1 2 2 2 2 1","calib_level":3}`, id, tmin, exp)
	}
	raw := `{"status":"COMPLETE","msg":"","data":[` +
		row("r01089_p_v1_056m46x28y43_f062", 294, 61300) + "," + // listed first, older
		row("r01089_p_v2_056m46x28y43_f062", 294, 61310) + "," + // same exposure, newer
		row("r01089_p_v3_056m46x28y43_f062", 100, 61320) + "]}"
	ix, err := parseMASTIndex([]byte(raw))
	if err != nil || len(ix.Cells) != 1 {
		t.Fatal(err)
	}
	c := ix.Cells[0]
	if got := c.ByFilt["F062"].ObsID; got != "r01089_p_v1_056m46x28y43_f062" {
		t.Fatalf("longest visit %s; earlier versions chose (and cached) v1", got)
	}
	if vs := c.Visits["F062"]; len(vs) != 3 || vs[2].ExpTime != 100 {
		t.Fatalf("visits %v", vs)
	}
}

// A visit shifted against the stack disagrees almost everywhere there are
// stars, so it is left out instead of blurring them or cutting holes.
func TestStackLeavesOutShiftedVisit(t *testing.T) {
	const n = 256
	m := &MAST{Root: t.TempDir(), MaxVisits: 4}
	grid := &wcs.TAN{CRVal: [2]float64{250, 36}, CD: [2][2]float64{{-1e-5, 0}, {0, 1e-5}}}
	c := &mastCell{ID: "249p38x1y1", Filters: []string{"F087"}, ByFilt: map[string]mastObs{}, Visits: map[string][]mastObs{}}
	for k, shift := range []int{0, 3} {
		pix := make([]float32, n*n)
		for i := range pix {
			pix[i] = 10 + float32((i*7919+k*31)%11)/50 - 0.1
		}
		for y := 4; y < n-8; y += 6 { // a crowded field
			for x := 4; x < n-8; x += 6 {
				for dy := range 2 {
					for dx := range 2 {
						pix[(y+dy)*n+x+dx+shift] += 50
					}
				}
			}
		}
		o := mastObs{ObsID: fmt.Sprintf("r1_p_v%d_249p38x1y1_f087", k), ExpTime: 300}
		c.Visits["F087"] = append(c.Visits["F087"], o)
		savePlane(m.visitBase(o), pix)
		g, _ := json.Marshal(cellGeom{W: n, H: n, WCS: grid})
		os.WriteFile(m.visitBase(o)+".json", g, 0o644)
	}
	c.ByFilt["F087"] = c.Visits["F087"][0]
	ch, sm, err := m.stack(context.Background(), c, "F087", func(float64, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(sm.Visits) != 1 {
		t.Fatalf("stacked %v; the shifted visit should be left out", sm.Visits)
	}
	if v := ch.Pix[10*n+10]; math.Abs(float64(v-60)) > 0.5 {
		t.Fatalf("star %v, want 60 from the first visit alone", v)
	}
}

func TestNearEdge(t *testing.T) {
	const w, h = 20, 10
	pix := make([]float32, w*h)
	for y := range h {
		for x := 12; x < w; x++ {
			pix[y*w+x] = float32(math.NaN()) // right part missing
		}
	}
	e := nearEdge(pix, w, h, 3)
	for y := range h {
		for x := range w {
			want := x >= 9 && x < 12 // valid and within 3 px of x=12
			if e[y*w+x] != want {
				t.Fatalf("(%d,%d) near edge %v, want %v", x, y, e[y*w+x], want)
			}
		}
	}
}

// A stack made under an older rule still opens, but the cell counts as not
// complete, so it is rebuilt in the background.
func TestOldRuleStackRebuilt(t *testing.T) {
	m := &MAST{Root: t.TempDir(), MaxVisits: 4}
	c := &mastCell{ID: "249p38x1y1", Filters: []string{"F087"}, ByFilt: map[string]mastObs{}, Visits: map[string][]mastObs{}}
	for k := range 2 {
		c.Visits["F087"] = append(c.Visits["F087"], mastObs{ObsID: fmt.Sprintf("r1_p_v%d_249p38x1y1_f087", k), ExpTime: 300})
	}
	c.ByFilt["F087"] = c.Visits["F087"][0]
	base := m.stackBase(c, "F087")
	os.MkdirAll(filepath.Dir(base), 0o755)
	savePlane(base, make([]float32, 16))
	for rule, want := range map[int]bool{1: false, stackRule: true} {
		mj, _ := json.Marshal(stackMeta{cellGeom: cellGeom{W: 4, H: 4}, Visits: []string{"a", "b"}, Rule: rule})
		os.WriteFile(base+".json", mj, 0o644)
		if _, _, ok := m.loadStack(c, "F087"); !ok {
			t.Fatalf("rule %d: stack does not open", rule)
		}
		if got := m.complete(c); got != want {
			t.Errorf("rule %d: complete %v, want %v", rule, got, want)
		}
	}
}
