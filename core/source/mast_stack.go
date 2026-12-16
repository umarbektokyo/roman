package source

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Stacking visits. A sky cell is often observed several times per filter
// (in program 1006 most cell-filters have 9 or more level-3 visit coadds).
// Adding the deepest few lowers the noise by about √(total / longest
// exposure) and fills gaps one visit left. All visit coadds of one sky cell
// share its pixel grid (checked: same size and reference pixel), so stacking
// is a per-pixel weighted mean, after matching each visit's sky level to the
// stack so far. Satellite trails and cosmic rays that one visit's coadd kept
// (seen in Orion, Dec 2026) would come through that mean faintly, so where
// one side is at the local background and the other more than 5σ above it,
// the background side wins. Real sources are bright in every visit and are
// simply averaged (an earlier rule that also compared bright pixels cut up
// to 1.5 % of M13's crowded star field). The result is cached as one plane per cell-filter
// (<cell>_<filter>_stack.f16, see planecache.go) and the visit files it was
// made from are removed.

// defaultMaxVisits is how many visits per filter are stacked unless
// MAST.MaxVisits says otherwise.
const defaultMaxVisits = 4

func (m *MAST) maxVisits() int {
	if m.MaxVisits <= 0 {
		return defaultMaxVisits
	}
	return min(m.MaxVisits, 8) // the stack's coverage mask is 8 bits
}

// visits returns the visits to stack for filter f of cell c: the longest
// exposures first. Visits listed with no exposure time are left out when
// there are others: they would weigh nothing and still cost a download.
func (m *MAST) visits(c *mastCell, f string) []mastObs {
	var vs []mastObs
	for _, o := range c.Visits[f] {
		if o.ExpTime > 0 {
			vs = append(vs, o)
		}
	}
	if len(vs) == 0 {
		vs = c.Visits[f][:min(1, len(c.Visits[f]))]
	}
	return vs[:min(len(vs), m.maxVisits())]
}

// stacks reports whether filter f of cell c is read from a stack (more than
// one visit to combine).
func (m *MAST) stacks(c *mastCell, f string) bool { return len(m.visits(c, f)) > 1 }

func (m *MAST) stackBase(c *mastCell, f string) string {
	return filepath.Join(m.Root, "cells", c.ID+"_"+strings.ToLower(f)+"_stack")
}

func (m *MAST) visitBase(o mastObs) string {
	return filepath.Join(m.Root, "cells", o.ObsID+"_coadd")
}

// stackMeta is <cell>_<filter>_stack.json.
type stackMeta struct {
	cellGeom
	Visits  []string `json:"visits"`  // obs_id of every visit in the stack
	ExpTime float64  `json:"exptime"` // their total exposure, s
	Rule    int      `json:"rule"`    // stackRule when it was made
}

// stackRule numbers the stacking rules. Stacks made under an older rule are
// still opened, and rebuilt in the background like a cell not yet stacked.
// 2: background-based rejection, coverage edges, mismatched visits left out.
const stackRule = 2

// stackCurrent reports whether filter f of cell c has a stack made under the
// current rule.
func (m *MAST) stackCurrent(c *mastCell, f string) bool {
	base := m.stackBase(c, f)
	var sm stackMeta
	mj, err := os.ReadFile(base + ".json")
	return err == nil && json.Unmarshal(mj, &sm) == nil && sm.Rule == stackRule && hasPlane(base)
}

// loadStack reads a cached stack.
func (m *MAST) loadStack(c *mastCell, f string) (Channel, stackMeta, bool) {
	var sm stackMeta
	base := m.stackBase(c, f)
	mj, err := os.ReadFile(base + ".json")
	if err != nil || json.Unmarshal(mj, &sm) != nil {
		return Channel{}, sm, false
	}
	pix, ok := loadPlane(base, sm.W*sm.H)
	if !ok {
		return Channel{}, sm, false
	}
	return Channel{Unit: sm.Unit, Pix: pix}, sm, true
}

// filterPlane returns filter f of cell c the quickest way: its stack if one
// is on disk, else its longest visit (downloaded if need be). n is how many
// visits the plane holds. Stacking happens in upgrade.
func (m *MAST) filterPlane(ctx context.Context, c *mastCell, f string, p Progress) (ch Channel, g cellGeom, n int, err error) {
	if m.stacks(c, f) {
		if ch, sm, ok := m.loadStack(c, f); ok {
			p(1, "cached")
			return ch, sm.cellGeom, len(sm.Visits), nil
		}
	}
	ch, g, err = m.cellPlane(ctx, c.ByFilt[f].ObsID+"_coadd.asdf", p)
	return ch, g, 1, err
}

// stack downloads (or reads) the visits of one cell-filter one after
// another, combines them and caches the result. Progress counts the visits;
// the stage keeps cellPlane's "downloading · N MB" form, with N the total
// for this filter so far, so Fetch can add the filters up.
func (m *MAST) stack(ctx context.Context, c *mastCell, f string, p Progress) (Channel, stackMeta, error) {
	vs := m.visits(c, f)
	sm := stackMeta{Rule: stackRule}
	var acc []float32
	var bits []uint8
	var weights []float32
	var noise float32 // of the stack so far: the longest visit's (an upper bound)
	var bg offGrid    // local background (sky and nebula) of the longest visit
	left, replaced := 0, 0
	var mbBefore float64
	var lastErr error
	for k, o := range vs {
		var mb float64
		ch, g, err := m.cellPlane(ctx, o.ObsID+"_coadd.asdf", func(fr float64, s string) {
			if _, e := fmt.Sscanf(s, "downloading · %f MB", &mb); e == nil {
				s = fmt.Sprintf("downloading · %.0f MB", mbBefore+mb)
			}
			p((float64(k)+fr)/float64(len(vs)), s)
		})
		mbBefore += mb
		if err != nil {
			if ctx.Err() != nil {
				return Channel{}, sm, ctx.Err()
			}
			// a visit that is listed but cannot be read: stack the others
			log.Printf("mast: %s %s: visit %s skipped: %v", c.ID, f, o.ObsID, err)
			lastErr = err
			continue
		}
		pix := ch.Pix
		if acc == nil {
			sm.cellGeom = g
			acc = make([]float32, len(pix))
			bits = make([]uint8, len(pix))
		} else if !sameGrid(g, sm.cellGeom) {
			log.Printf("mast: %s %s: visit %s is on another pixel grid, skipped", c.ID, f, o.ObsID)
			continue
		}
		DropNegative(pix, 20) // before averaging: the artifacts are -1e6 and below
		w := float32(max(o.ExpTime, 1))
		weights = append(weights, w)
		var off offGrid // zero for the first visit
		if len(weights) > 1 {
			prev := maskWeights(weights[:len(weights)-1])
			off = offsetGrid(pix, acc, bits, prev, g.W, g.H, skyOffset(pix, acc, bits, weights[:len(weights)-1]))
		}
		bit := uint8(1) << (len(weights) - 1)
		own := levelGrid(pix, g.W, g.H)
		sig := visitNoise(pix, g.W, own)
		if len(weights) == 1 {
			noise, bg = sig, own
		}
		ws := maskWeights(weights[:len(weights)-1])
		lim := 5 * float32(math.Hypot(float64(sig), float64(noise)))
		// A visit that disagrees with the stack in many places is not
		// trails and cosmic rays: it is shifted or blurred against the
		// others (seen in M13: 4 to 5 % of pixels). Averaging it in would
		// blur the stars and rejecting cuts holes, so it is left out.
		var edge []bool // pixels near this visit's coverage edge: fill gaps only
		if len(weights) > 1 {
			edge = nearEdge(pix, g.W, g.H, edgeMargin)
			if share := disagreement(pix, acc, bits, ws, off, bg, lim, g.W, edge); share > maxDisagree {
				log.Printf("mast: %s %s: visit %s left out: it disagrees with the stack on %.1f %% of their pixels (shifted or blurred?)", c.ID, f, o.ObsID, 100*share)
				weights = weights[:len(weights)-1]
				continue
			}
			if sc := compareStars(pix, acc, bits, ws, off, bg, noise, g.W, g.H); !sc.matches() {
				log.Printf("mast: %s %s: visit %s left out: on %d stars it differs from the stack: shift %.2f, %.2f px, width ×%.2f, flux ×%.2f", c.ID, f, o.ObsID, sc.n, sc.dx, sc.dy, sc.width, sc.flux)
				weights = weights[:len(weights)-1]
				continue
			}
		}
		for i, x := range pix {
			if x != x {
				continue
			}
			px, py := i%g.W, i/g.W
			x -= off.at(px, py)
			// A trail or cosmic ray: one side is at the local background, the
			// other far above it. A pixel bright in both is a real source
			// (star cores differ a lot between dithered visits) and is
			// averaged like any other.
			if b := bits[i]; b != 0 {
				if edge != nil && edge[i] {
					continue
				}
				m := acc[i] / ws[b]
				if d := x - m; (d > lim || d < -lim) && min(m, x)-bg.at(px, py) <= lim {
					if d > 0 { // this visit is the bright one: leave it out here
						left++
						continue
					}
					acc[i], bits[i] = 0, 0 // the stack is: this visit replaces it here
					replaced++
				}
			}
			acc[i] += x * w
			bits[i] |= bit
		}
		sm.Visits = append(sm.Visits, o.ObsID)
		sm.ExpTime += o.ExpTime
	}
	if acc == nil {
		return Channel{}, sm, lastErr
	}
	wsum := maskWeights(weights)
	out := acc // reuse: each pixel is read once, then written
	nan := float32(math.NaN())
	for i, b := range bits {
		if b == 0 {
			out[i] = nan
		} else {
			out[i] = acc[i] / wsum[b]
		}
	}
	base := m.stackBase(c, f)
	if err := savePlane(base, out); err != nil {
		return Channel{}, sm, err
	}
	mj, _ := json.Marshal(sm)
	if err := writeAtomic(base+".json", mj); err != nil {
		return Channel{}, sm, err
	}
	for _, o := range vs { // the stack has them now
		os.Remove(m.visitBase(o) + ".f16")
		os.Remove(m.visitBase(o) + ".f32")
		os.Remove(m.visitBase(o) + ".json")
	}
	if left+replaced > 0 {
		log.Printf("mast: %s %s: %d visits stacked; %d px of trails or cosmic rays left out (%.2f %%), %d of them already in the stack", c.ID, f, len(sm.Visits), left+replaced, 100*float64(left+replaced)/float64(len(acc)), replaced)
	}
	p(1, fmt.Sprintf("stacked %d visits", len(sm.Visits)))
	return Channel{Unit: sm.Unit, Pix: out}, sm, nil
}

// maxDisagree is the share of shared pixels over which a visit may disagree
// with the stack (trails and cosmic rays, about 0.5 % in Orion) and still be
// stacked.
const maxDisagree = 0.02

// disagreement is the share of pixels, among those both a visit and the stack
// have, where the stacking rule would leave one side out.
func disagreement(pix, acc []float32, bits []uint8, ws [256]float32, off, bg offGrid, lim float32, w int, edge []bool) float64 {
	var both, out int
	for i := 0; i < len(pix); i += 3 {
		x, b := pix[i], bits[i]
		if x != x || b == 0 || edge[i] {
			continue
		}
		both++
		px, py := i%w, i/w
		x -= off.at(px, py)
		m := acc[i] / ws[b]
		if d := x - m; (d > lim || d < -lim) && min(m, x)-bg.at(px, py) <= lim {
			out++
		}
	}
	if both == 0 {
		return 0
	}
	return float64(out) / float64(both)
}

// starCheck compares the bright stars of a visit with the stack's.
type starCheck struct {
	n                   int     // stars compared
	dx, dy, width, flux float64 // medians: visit − stack (px), visit / stack
}

// matches reports whether a visit's stars agree with the stack's. Visits of
// one cell can come from campaigns weeks apart: in M13 (Dec 2026) a later
// F087 visit had stars 20 % wider and a later F213 one 19 % fainter, and
// stacking them blurs or dims the picture. With fewer than 30 stars there is
// too little to judge, and the visit is stacked.
func (c starCheck) matches() bool {
	if c.n < 30 {
		return true
	}
	return math.Abs(c.dx) <= 0.5 && math.Abs(c.dy) <= 0.5 && c.width >= 0.9 && c.width <= 1.1 && c.flux >= 0.85 && c.flux <= 1.15
}

// compareStars finds bright stars in the stack (peaks 100σ over the local
// background) and measures each in the stack and in the visit: centroid,
// width (second moment) and flux over a 13 px box, less its border median.
func compareStars(pix, acc []float32, bits []uint8, ws [256]float32, off, bg offGrid, noise float32, w, h int) starCheck {
	stack := func(i int) float32 {
		if b := bits[i]; b != 0 {
			return acc[i] / ws[b]
		}
		return float32(math.NaN())
	}
	visit := func(i int) float32 { return pix[i] - off.at(i%w, i/w) }
	const r = 6
	var dxs, dys, wr, fr []float64
	for y := 20; y < h-20; y += 2 {
		for x := 20; x < w-20; x += 2 {
			i := y*w + x
			v := stack(i)
			if v != v || v-bg.at(x, y) < 100*noise || pix[i] != pix[i] {
				continue
			}
			peak := true
			for dy := -3; dy <= 3 && peak; dy++ {
				for dx := -3; dx <= 3; dx++ {
					if stack(i+dy*w+dx) > v {
						peak = false
						break
					}
				}
			}
			if !peak {
				continue
			}
			sx, sy, sw, sf, ok1 := starMoments(stack, x, y, w, r)
			vx, vy, vw, vf, ok2 := starMoments(visit, x, y, w, r)
			if !ok1 || !ok2 || sw <= 0 || sf <= 0 {
				continue
			}
			dxs, dys = append(dxs, vx-sx), append(dys, vy-sy)
			wr, fr = append(wr, vw/sw), append(fr, vf/sf)
		}
	}
	c := starCheck{n: len(dxs)}
	if c.n > 0 {
		c.dx, c.dy, c.width, c.flux = median64(dxs), median64(dys), median64(wr), median64(fr)
	}
	return c
}

// starMoments measures one star in a (2r+1)² box around (cx, cy).
func starMoments(at func(int) float32, cx, cy, w, r int) (x, y, width, flux float64, ok bool) {
	var ring []float64
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if dx == -r || dx == r || dy == -r || dy == r {
				v := at((cy+dy)*w + cx + dx)
				if v != v {
					return 0, 0, 0, 0, false
				}
				ring = append(ring, float64(v))
			}
		}
	}
	base := median64(ring)
	var sx, sy, sxx, s float64
	for dy := -r + 1; dy < r; dy++ {
		for dx := -r + 1; dx < r; dx++ {
			v := float64(at((cy+dy)*w+cx+dx)) - base
			if v != v {
				return 0, 0, 0, 0, false
			}
			if v > 0 {
				s += v
				sx += v * float64(dx)
				sy += v * float64(dy)
				sxx += v * float64(dx*dx+dy*dy)
			}
		}
	}
	if s <= 0 {
		return 0, 0, 0, 0, false
	}
	x, y = sx/s, sy/s
	return x, y, math.Sqrt(max(sxx/s-x*x-y*y, 0)), s, true
}

func median64(v []float64) float64 {
	s := slices.Clone(v)
	slices.Sort(s)
	return s[len(s)/2]
}

// edgeMargin is how far from the edge of its coverage a visit coadd is poor:
// fewer exposures there, and ramps. Measured in Orion (Dec 2026): within
// 64 px of a short visit's edge 7 to 47 % of pixels disagreed with the
// longest visit by more than 5σ, beyond it 0.1 %.
const edgeMargin = 64

// nearEdge marks the valid pixels within about r px of the edge of a
// visit's coverage. Coverage is judged on blocks of r/4 px (mostly valid or
// not), so the small holes inside it (saturated star cores, removed
// artifacts) do not count as edges.
func nearEdge(pix []float32, w, h, r int) []bool {
	b := max(1, r/4)
	bw, bh := (w+b-1)/b, (h+b-1)/b
	valid := make([]int32, bw*bh)
	total := make([]int32, bw*bh)
	for i, v := range pix {
		k := (i/w/b)*bw + (i%w)/b
		total[k]++
		if v == v {
			valid[k]++
		}
	}
	rb := (r + b - 1) / b
	near := make([]bool, bw*bh)
	for by := range bh {
		for bx := range bw {
		search:
			for y := max(by-rb, 0); y <= min(by+rb, bh-1); y++ {
				for x := max(bx-rb, 0); x <= min(bx+rb, bw-1); x++ {
					if k := y*bw + x; 2*valid[k] <= total[k] {
						near[by*bw+bx] = true
						break search
					}
				}
			}
		}
	}
	out := make([]bool, len(pix))
	for i, v := range pix {
		out[i] = v == v && near[(i/w/b)*bw+(i%w)/b]
	}
	return out
}

// skyLevel is the median of a sample of a plane's pixels.
func skyLevel(pix []float32) float32 {
	var s []float32
	for i := 0; i < len(pix); i += 101 {
		if v := pix[i]; v == v {
			s = append(s, v)
		}
	}
	if len(s) == 0 {
		return 0
	}
	slices.Sort(s)
	return s[len(s)/2]
}

// visitNoise estimates a plane's pixel noise: the robust spread (1.4826 ×
// median absolute deviation) of pixels around their local background, from
// a sample. Differences of nearby pixels would underestimate it, because
// coadd pixels are correlated over several pixels.
func visitNoise(pix []float32, w int, bg offGrid) float32 {
	var d []float32
	for i := 0; i < len(pix); i += 37 {
		if v := pix[i]; v == v {
			d = append(d, float32(math.Abs(float64(v-bg.at(i%w, i/w)))))
		}
	}
	if len(d) < 100 {
		return 0
	}
	slices.Sort(d)
	return 1.4826 * d[len(d)/2]
}

// sameGrid reports whether two visit coadds share a pixel grid.
func sameGrid(a, b cellGeom) bool {
	if a.W != b.W || a.H != b.H || (a.WCS == nil) != (b.WCS == nil) {
		return false
	}
	return a.WCS == nil || (math.Abs(a.WCS.CRPix[0]-b.WCS.CRPix[0]) < 1e-3 && math.Abs(a.WCS.CRPix[1]-b.WCS.CRPix[1]) < 1e-3)
}

// maskWeights returns, for every 8-bit coverage mask, the summed weight of
// the visits in it.
func maskWeights(weights []float32) [256]float32 {
	var ws [256]float32
	for b := 1; b < 256; b++ {
		for k, w := range weights {
			if b&(1<<k) != 0 {
				ws[b] += w
			}
		}
	}
	return ws
}

// offBlock is the block size, in pixels, over which visits' sky levels are
// matched. Visits of one cell differ by a gradient, not only a constant (seen
// in Orion F146: a single offset left 1.8 % of the sky more than 5σ apart),
// so the offset is measured per block and interpolated between them.
const offBlock = 128

// offGrid is how much brighter a visit is than the stack, per block.
type offGrid struct {
	nx, ny int
	v      []float32
}

// offsetGrid measures the median difference between a visit and the stack in
// every block where both have enough pixels; other blocks get global.
func offsetGrid(cur, acc []float32, bits []uint8, ws [256]float32, w, h int, global float32) offGrid {
	return blockMedians(w, h, global, func(i int) (float32, bool) {
		c, b := cur[i], bits[i]
		if c != c || b == 0 {
			return 0, false
		}
		return c - acc[i]/ws[b], true
	})
}

// levelGrid is a plane's local background: the median of every block, which
// stars barely move. Blocks with too little data get the overall median.
func levelGrid(pix []float32, w, h int) offGrid {
	return blockMedians(w, h, skyLevel(pix), func(i int) (float32, bool) { return pix[i], pix[i] == pix[i] })
}

// blockMedians is the median of value over every offBlock² block (every 3rd
// pixel each way), or fallback where fewer than 200 are valid.
func blockMedians(w, h int, fallback float32, value func(i int) (float32, bool)) offGrid {
	g := offGrid{nx: (w + offBlock - 1) / offBlock, ny: (h + offBlock - 1) / offBlock}
	g.v = make([]float32, g.nx*g.ny)
	var buf []float32
	for by := range g.ny {
		for bx := range g.nx {
			buf = buf[:0]
			for y := by * offBlock; y < min(h, (by+1)*offBlock); y += 3 {
				for x := bx * offBlock; x < min(w, (bx+1)*offBlock); x += 3 {
					if v, ok := value(y*w + x); ok {
						buf = append(buf, v)
					}
				}
			}
			v := fallback
			if len(buf) >= 200 {
				slices.Sort(buf)
				v = buf[len(buf)/2]
			}
			g.v[by*g.nx+bx] = v
		}
	}
	return g
}

// at is the offset at pixel (x, y), bilinear between block centres.
func (g offGrid) at(x, y int) float32 {
	if g.v == nil {
		return 0
	}
	// between block centres it interpolates; past the outer ones (half a
	// block at each edge) it carries the slope on
	coord := func(p, n int) (int, int, float32) {
		if n == 1 {
			return 0, 0, 0
		}
		f := (float32(p)+0.5)/offBlock - 0.5
		i := min(max(int(math.Floor(float64(f))), 0), n-2)
		return i, i + 1, f - float32(i)
	}
	x0, x1, tx := coord(x, g.nx)
	y0, y1, ty := coord(y, g.ny)
	a := g.v[y0*g.nx+x0]*(1-tx) + g.v[y0*g.nx+x1]*tx
	b := g.v[y1*g.nx+x0]*(1-tx) + g.v[y1*g.nx+x1]*tx
	return a*(1-ty) + b*ty
}

// skyOffset is how much brighter the new visit's sky is than the stack so
// far (weights are the visits already in it): the median difference where
// both have data, from every 7th pixel. With too little overlap it compares
// their 10th percentiles instead.
func skyOffset(cur, acc []float32, bits []uint8, weights []float32) float32 {
	ws := maskWeights(weights)
	var diffs, a, c []float32
	for i := 0; i < len(cur); i += 7 {
		x := cur[i]
		if x != x {
			continue
		}
		c = append(c, x)
		if bits[i] != 0 {
			diffs = append(diffs, x-acc[i]/ws[bits[i]])
		}
	}
	if len(diffs) >= 2000 {
		slices.Sort(diffs)
		return diffs[len(diffs)/2]
	}
	for i := 0; i < len(acc); i += 7 {
		if bits[i] != 0 {
			a = append(a, acc[i]/ws[bits[i]])
		}
	}
	if len(a) == 0 || len(c) == 0 {
		return 0
	}
	slices.Sort(a)
	slices.Sort(c)
	return c[len(c)/10] - a[len(a)/10]
}

// stackNote says how many visits each filter's plane holds.
func stackNote(filters []string, used []int) string {
	lo, hi := used[0], used[0]
	for _, n := range used {
		lo, hi = min(lo, n), max(hi, n)
	}
	const pre = "Level-3 sky-cell coadds from the Roman pipeline (romancal)"
	switch {
	case hi == 1:
		return pre + ", one visit per filter (the longest exposure)."
	case lo == hi:
		return fmt.Sprintf("%s, %d visits per filter stacked: weighted by exposure time, sky levels matched.", pre, hi)
	}
	parts := make([]string, len(filters))
	for i, f := range filters {
		parts[i] = fmt.Sprintf("%s %d", f, used[i])
	}
	return fmt.Sprintf("%s, visits stacked per filter (%s): weighted by exposure time, sky levels matched.", pre, strings.Join(parts, ", "))
}

// complete reports whether every filter of c is on disk in its final form:
// stacked where there is more than one visit.
func (m *MAST) complete(c *mastCell) bool {
	for _, f := range c.Filters {
		if m.stacks(c, f) {
			if !m.stackCurrent(c, f) {
				return false
			}
		} else if !hasPlane(m.visitBase(c.ByFilt[f])) {
			return false
		}
	}
	return true
}

// upgrade stacks, in the background, the filters of a cell that opened from
// single visits, then calls OnDeeper. It takes a download slot one filter at a
// time, so it never holds up a cell someone is waiting for for long.
func (m *MAST) upgrade(c *mastCell) {
	if _, busy := m.upgrading.LoadOrStore(c.ID, true); busy {
		return
	}
	go func() {
		defer m.upgrading.Delete(c.ID)
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		m.dlOnce.Do(func() { m.dl = make(chan struct{}, maxDownloads) })
		t0 := time.Now()
		n := 0
		for _, f := range c.Filters {
			if !m.stacks(c, f) || m.stackCurrent(c, f) {
				continue
			}
			select {
			case m.dl <- struct{}{}:
			case <-ctx.Done():
				return
			}
			_, sm, err := m.stack(ctx, c, f, func(float64, string) {})
			<-m.dl
			if err != nil {
				log.Printf("mast: stacking %s %s in the background: %v", c.ID, f, err)
				return
			}
			n += len(sm.Visits)
		}
		if m.CacheBytes > 0 {
			m.trim(c)
		}
		log.Printf("mast: %s stacked in the background (%d visits, %.0f s)", c.ID, n, time.Since(t0).Seconds())
		if m.OnDeeper != nil {
			m.OnDeeper(c.ID)
		}
	}()
}
