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
// (seen in Orion, Dec 2026) would come through that mean faintly, so where a
// visit and the stack disagree by more than the noise allows, the lower value
// wins: those defects are always too bright. The result is cached as one plane per cell-filter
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
	var sm stackMeta
	var acc []float32
	var bits []uint8
	var weights []float32
	var noise, sky float32                  // of the stack so far: the longest visit's noise (an upper bound) and sky level
	onSky, onSource, stackBright := 0, 0, 0 // pixels left out: by where, and how many because the stack was the bright one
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
		sig := visitNoise(pix, g.W)
		if len(weights) == 1 {
			noise, sky = sig, skyLevel(pix)
		}
		ws := maskWeights(weights[:len(weights)-1])
		lim := 5 * float32(math.Hypot(float64(sig), float64(noise)))
		for i, x := range pix {
			if x != x {
				continue
			}
			x -= off.at(i%g.W, i/g.W)
			if b := bits[i]; b != 0 {
				m := acc[i] / ws[b]
				// 50 % of the brighter value on top of the noise: star cores
				// differ that much between dithered visits, trails on the sky
				// stand far above it
				d, tol := x-m, lim+0.5*max(m-sky, x-sky, 0)
				if d > tol || d < -tol {
					if min(m, x)-sky > lim {
						onSource++
					} else {
						onSky++
					}
				}
				switch {
				case d > tol: // this visit is too bright here: leave it out
					continue
				case d < -tol: // the stack is: this visit replaces it here
					acc[i], bits[i] = 0, 0
					stackBright++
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
	if onSky+onSource > 0 {
		log.Printf("mast: %s %s: %d visits stacked; where visits disagreed (trails, cosmic rays) the lower value was kept: %d px on sky, %d on sources (%d of them where the stack was the bright one)", c.ID, f, len(sm.Visits), onSky, onSource, stackBright)
	}
	p(1, fmt.Sprintf("stacked %d visits", len(sm.Visits)))
	return Channel{Unit: sm.Unit, Pix: out}, sm, nil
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

// visitNoise estimates a plane's pixel noise: the robust spread of each
// pixel against the mean of its neighbours 3 px left and right (coadd pixels
// next to each other are correlated), from a sample.
func visitNoise(pix []float32, w int) float32 {
	var d []float32
	for i := 3; i+3 < len(pix); i += 37 {
		if x := i % w; x < 3 || x+3 >= w {
			continue
		}
		a, b, c := pix[i], pix[i-3], pix[i+3]
		if a == a && b == b && c == c {
			d = append(d, a-(b+c)/2)
		}
	}
	if len(d) < 100 {
		return 0
	}
	slices.Sort(d)
	med := d[len(d)/2]
	for i := range d {
		d[i] = float32(math.Abs(float64(d[i] - med)))
	}
	slices.Sort(d)
	return 1.4826 * d[len(d)/2] / float32(math.Sqrt(1.5))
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
	g := offGrid{nx: (w + offBlock - 1) / offBlock, ny: (h + offBlock - 1) / offBlock}
	g.v = make([]float32, g.nx*g.ny)
	var buf []float32
	for by := range g.ny {
		for bx := range g.nx {
			buf = buf[:0]
			for y := by * offBlock; y < min(h, (by+1)*offBlock); y += 3 {
				for x := bx * offBlock; x < min(w, (bx+1)*offBlock); x += 3 {
					i := y*w + x
					if c, b := cur[i], bits[i]; c == c && b != 0 {
						buf = append(buf, c-acc[i]/ws[b])
					}
				}
			}
			v := global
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
			if !hasPlane(m.stackBase(c, f)) {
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
			if !m.stacks(c, f) || hasPlane(m.stackBase(c, f)) {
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
