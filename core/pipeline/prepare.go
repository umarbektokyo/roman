// Package pipeline turns raw float images into display images.
//
// Two halves:
//   - Prepare (this file): non-local work done once per region on the server:
//     fill hot-pixel holes, remove the sky gradient, measure statistics.
//   - Render (render.go): the per-pixel stages. web/gl.js runs the same math
//     on the GPU for live sliders; Render is the reference used for exports
//     and golden tests. Change them together.
package pipeline

import (
	"math"
	"slices"
	"sync"

	"github.com/umarbektokyo/roman/core/source"
)

// Stats describes one channel after preparation (raw units).
type Stats struct {
	Filter     string     `json:"filter"`
	Valid      int        `json:"valid"`
	Min        float64    `json:"min"`
	Max        float64    `json:"max"`
	Median     float64    `json:"median"`
	Sigma      float64    `json:"sigma"`      // robust noise (1.4826·MAD)
	Pct        []Pct      `json:"pct"`        // selected percentiles
	Background [3]float64 `json:"background"` // plane a + b·x + c·y that was subtracted
	Hist       Histogram  `json:"hist"`
	Scale      float64    `json:"scale"` // tiles carry value/Scale so they fit float16
}

// Pct is one percentile.
type Pct struct {
	P float64 `json:"p"`
	V float64 `json:"v"`
}

// Histogram bins are equal-width in u = asinh((v-Lo)/K), from v=Lo to v=Hi,
// so both the sky peak and the long bright tail are readable.
type Histogram struct {
	Lo     float64 `json:"lo"`
	Hi     float64 `json:"hi"`
	K      float64 `json:"k"`
	Counts []int   `json:"counts"`
}

// HistX maps a value to [0,1] along the histogram axis (web/app.js mirrors it).
func (h Histogram) HistX(v float64) float64 {
	return math.Asinh((v-h.Lo)/h.K) / math.Asinh((h.Hi-h.Lo)/h.K)
}

// Prepared is a frame ready for rendering: background-subtracted channels.
type Prepared struct {
	Frame *source.Frame
	Stats []Stats

	starOnce sync.Once
	starless [][]float32 // see Starless
}

var pctList = []float64{0.1, 1, 5, 25, 50, 75, 95, 99, 99.5, 99.9, 99.95, 99.99}

// Prepare modifies fr's pixels in place (hole fill, background removal) and
// returns their statistics. Gaps (large NaN areas) stay NaN.
func Prepare(fr *source.Frame) *Prepared {
	p := &Prepared{Frame: fr, Stats: make([]Stats, len(fr.Channels))}
	var wg sync.WaitGroup // channels are independent: one core each
	for ci := range fr.Channels {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch := &fr.Channels[ci]
			if !fr.Prestretched {
				FillHoles(ch.Pix, fr.W, fr.H)
				FillHoles(ch.Pix, fr.W, fr.H)
			}
			var bg [3]float64
			if !fr.Prestretched {
				bg = FitBackground(ch.Pix, fr.W, fr.H)
				SubtractPlane(ch.Pix, fr.W, fr.H, bg)
			}
			st := Measure(ch.Pix)
			st.Filter = ch.Filter
			st.Background = bg
			p.Stats[ci] = st
		}()
	}
	wg.Wait()
	return p
}

// FillHoles replaces NaN pixels that have at least 5 valid neighbours (of 8)
// with the neighbours' median: removes masked hot pixels, keeps detector gaps.
func FillHoles(pix []float32, w, h int) {
	var fix []int
	var val []float32
	var nb [8]float32
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			i := y*w + x
			if !isNaN(pix[i]) {
				continue
			}
			n := 0
			for _, d := range [8]int{-w - 1, -w, -w + 1, -1, 1, w - 1, w, w + 1} {
				if v := pix[i+d]; !isNaN(v) {
					nb[n] = v
					n++
				}
			}
			if n >= 5 {
				s := nb[:n]
				slices.Sort(s)
				fix = append(fix, i)
				val = append(val, s[n/2])
			}
		}
	}
	for k, i := range fix {
		pix[i] = val[k]
	}
}

// FitBackground fits a plane to the sky. The image is cut into a coarse mesh;
// each cell's sky level is a sigma-clipped low percentile (so stars and
// nebulae don't count as sky); a least-squares plane goes through the cells.
// A plane removes gradients without eating large nebulae, which a fine mesh would.
func FitBackground(pix []float32, w, h int) [3]float64 {
	const cells = 8
	type pt struct{ x, y, v float64 }
	var pts []pt
	buf := make([]float64, 0, 4096)
	for cy := range cells {
		for cx := range cells {
			x0, x1 := cx*w/cells, (cx+1)*w/cells
			y0, y1 := cy*h/cells, (cy+1)*h/cells
			buf = buf[:0]
			step := max(1, (x1-x0)*(y1-y0)/4000)
			for i := 0; i < (x1-x0)*(y1-y0); i += step {
				v := pix[(y0+i/(x1-x0))*w+x0+i%(x1-x0)]
				if !isNaN(v) {
					buf = append(buf, float64(v))
				}
			}
			if len(buf) < 200 {
				continue
			}
			lvl := clippedLow(buf)
			pts = append(pts, pt{float64(x0+x1) / 2, float64(y0+y1) / 2, lvl})
		}
	}
	if len(pts) < 3 {
		return [3]float64{}
	}
	// robust: drop cells far above the median sky (nebula-filled), then fit
	vs := make([]float64, len(pts))
	for i, p := range pts {
		vs[i] = p.v
	}
	slices.Sort(vs)
	med := vs[len(vs)/2]
	mad := 0.0
	for i := range vs {
		vs[i] = math.Abs(vs[i] - med)
	}
	slices.Sort(vs)
	mad = 1.4826*vs[len(vs)/2] + 1e-12
	var sxx, sxy, syy, sx, sy, n, sv, sxv, syv float64
	for _, p := range pts {
		if p.v > med+2*mad {
			continue
		}
		sx += p.x
		sy += p.y
		sxx += p.x * p.x
		syy += p.y * p.y
		sxy += p.x * p.y
		sv += p.v
		sxv += p.x * p.v
		syv += p.y * p.v
		n++
	}
	// normal equations for v = a + b x + c y
	m := [3][4]float64{{n, sx, sy, sv}, {sx, sxx, sxy, sxv}, {sy, sxy, syy, syv}}
	sol, ok := solve3(m)
	if !ok {
		return [3]float64{med, 0, 0}
	}
	return sol
}

// clippedLow is the sky estimate of a cell: 3σ-clipped, then the 30th
// percentile of what's left (sky noise is symmetric, sources only add light).
func clippedLow(v []float64) float64 {
	slices.Sort(v)
	lo, hi := 0, len(v)
	for range 4 {
		med := v[(lo+hi)/2]
		sig := 1.4826 * madSorted(v[lo:hi], med)
		for lo < hi && v[lo] < med-3*sig {
			lo++
		}
		for hi > lo && v[hi-1] > med+3*sig {
			hi--
		}
	}
	return v[lo+(hi-lo)*3/10]
}

func madSorted(v []float64, med float64) float64 {
	d := make([]float64, len(v))
	for i, x := range v {
		d[i] = math.Abs(x - med)
	}
	slices.Sort(d)
	return d[len(d)/2]
}

func solve3(m [3][4]float64) ([3]float64, bool) {
	for c := range 3 {
		p := c
		for r := c + 1; r < 3; r++ {
			if math.Abs(m[r][c]) > math.Abs(m[p][c]) {
				p = r
			}
		}
		if math.Abs(m[p][c]) < 1e-12 {
			return [3]float64{}, false
		}
		m[c], m[p] = m[p], m[c]
		for r := range 3 {
			if r != c {
				f := m[r][c] / m[c][c]
				for k := c; k < 4; k++ {
					m[r][k] -= f * m[c][k]
				}
			}
		}
	}
	return [3]float64{m[0][3] / m[0][0], m[1][3] / m[1][1], m[2][3] / m[2][2]}, true
}

// SubtractPlane subtracts a + b·x + c·y.
func SubtractPlane(pix []float32, w, h int, p [3]float64) {
	for y := range h {
		for x := range w {
			pix[y*w+x] -= float32(p[0] + p[1]*float64(x) + p[2]*float64(y))
		}
	}
}

// Measure computes statistics from up to ~2M sampled valid pixels.
func Measure(pix []float32) Stats {
	step := max(1, len(pix)/2_000_000)
	s := make([]float64, 0, len(pix)/step+1)
	st := Stats{Min: math.Inf(1), Max: math.Inf(-1), Pct: []Pct{}}
	for i := 0; i < len(pix); i++ {
		v := pix[i]
		if isNaN(v) {
			continue
		}
		st.Valid++
		f := float64(v)
		st.Min = math.Min(st.Min, f)
		st.Max = math.Max(st.Max, f)
		if i%step == 0 {
			s = append(s, f)
		}
	}
	if len(s) == 0 {
		st.Min, st.Max, st.Scale = 0, 0, 1
		st.Hist = Histogram{K: 1, Counts: make([]int, 0)}
		return st
	}
	slices.Sort(s)
	q := func(p float64) float64 { return s[min(len(s)-1, int(p/100*float64(len(s))))] }
	st.Median = q(50)
	st.Sigma = 1.4826 * madSorted(s, st.Median)
	if st.Sigma == 0 {
		st.Sigma = (q(75) - q(25)) / 1.349
	}
	for _, p := range pctList {
		st.Pct = append(st.Pct, Pct{p, q(p)})
	}
	// histogram from just below the sky to past the bright end of interest
	lo := st.Median - 5*st.Sigma
	hi := q(99.99)
	if hi <= lo {
		hi = lo + 1
	}
	const nb = 256
	k := math.Max(2*st.Sigma, (hi-lo)*1e-4)
	st.Hist = Histogram{Lo: lo, Hi: hi, K: k, Counts: make([]int, nb)}
	for _, v := range s {
		b := int(st.Hist.HistX(v) * nb)
		if b >= 0 && b < nb {
			st.Hist.Counts[b]++
		}
	}
	st.Scale = math.Max(math.Abs(q(99.99)), math.Abs(st.Min)/100)
	if st.Scale == 0 || math.IsNaN(st.Scale) {
		st.Scale = 1
	}
	return st
}

// PctValue returns the stored percentile closest to p.
func (s *Stats) PctValue(p float64) float64 {
	best, bd := 0.0, math.Inf(1)
	for _, x := range s.Pct {
		if d := math.Abs(x.P - p); d < bd {
			best, bd = x.V, d
		}
	}
	return best
}

func isNaN(v float32) bool { return v != v }
