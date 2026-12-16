package pipeline

import (
	"math"
	"sync"
)

// Starless returns each channel with compact bright sources (stars, and
// small compact galaxies too) taken out, for the "stars" control. It is
// computed on first use and kept.
//
// Method: a grey-scale morphological opening (erode then dilate with a
// square of radius r) removes anything brighter than its surroundings and
// smaller than the square. Where the removed part stands clearly above the
// noise (5σ to 10σ, softly) it is subtracted; elsewhere the pixel is kept,
// so the sky's grain and extended light are untouched. r follows the pixel
// scale so the square is a little wider than Roman's PSF core.
func (p *Prepared) Starless() [][]float32 {
	p.starOnce.Do(func() {
		fr := p.Frame
		r := StarRadius(p)
		out := make([][]float32, len(fr.Channels))
		var wg sync.WaitGroup
		for c := range fr.Channels {
			wg.Add(1)
			go func() {
				defer wg.Done()
				out[c] = removeStars(fr.Channels[c].Pix, fr.W, fr.H, r, p.Stats[c].Median, p.Stats[c].Sigma)
			}()
		}
		wg.Wait()
		p.starless = out
	})
	return p.starless
}

// SetStarless supplies the starless layer (decoded from its pyramid) so a
// temporary full-resolution copy for an export does not compute it again.
// It has no effect once Starless has run.
func (p *Prepared) SetStarless(s [][]float32) {
	p.starOnce.Do(func() { p.starless = s })
}

// StarRadius is the opening radius in pixels: ≈0.25″, between 3 and 8 px.
func StarRadius(p *Prepared) int {
	if p.Frame.WCS == nil {
		return 3
	}
	r := int(math.Round(0.25 / p.Frame.WCS.PixelScaleArcsec()))
	return min(max(r, 3), 8)
}

func removeStars(pix []float32, W, H, r int, fill, sigma float64) []float32 {
	x := make([]float32, len(pix))
	for i, v := range pix {
		if v != v {
			x[i] = float32(fill) // gaps: neutral for the min/max filters
		} else {
			x[i] = v
		}
	}
	open := filter2D(filter2D(x, W, H, r, false), W, H, r, true)
	// soft mask of "clearly a compact source", widened by one pixel
	m := make([]float32, len(x))
	lo, hi := 5*sigma, 10*sigma // an opening of pure noise leaves residuals up to ~4σ
	for i := range x {
		m[i] = float32(smoothstep(lo, hi, float64(x[i]-open[i])))
	}
	m = filter2D(m, W, H, 1, true)
	out := make([]float32, len(x))
	for i := range x {
		if pix[i] != pix[i] {
			out[i] = pix[i]
			continue
		}
		res := x[i] - open[i]
		out[i] = x[i] - res*m[i]
	}
	return out
}

// filter2D is a separable sliding minimum (or maximum) over a (2r+1)² square.
func filter2D(src []float32, W, H, r int, isMax bool) []float32 {
	tmp := make([]float32, len(src))
	dst := make([]float32, len(src))
	parallelRows(H, func(y int) {
		buf := newLineBuf(W, r)
		slide(src[y*W:(y+1)*W], tmp[y*W:(y+1)*W], r, isMax, buf)
	})
	parallelRows(W, func(x int) {
		buf := newLineBuf(H, r)
		col, res := make([]float32, H), make([]float32, H)
		for y := range H {
			col[y] = tmp[y*W+x]
		}
		slide(col, res, r, isMax, buf)
		for y := range H {
			dst[y*W+x] = res[y]
		}
	})
	return dst
}

type lineBuf struct{ p, g, h []float32 }

func newLineBuf(n, r int) *lineBuf {
	m := n + 2*r
	return &lineBuf{make([]float32, m), make([]float32, m), make([]float32, m)}
}

// slide is van Herk / Gil-Werman: O(n) whatever the window, using block
// prefix and suffix extrema. Outside the line counts as neutral.
func slide(line, out []float32, r int, isMax bool, b *lineBuf) {
	n, w := len(line), 2*r+1
	m := n + 2*r
	id := float32(math.Inf(1))
	op := func(a, c float32) float32 { return min(a, c) }
	if isMax {
		id = float32(math.Inf(-1))
		op = func(a, c float32) float32 { return max(a, c) }
	}
	p, g, h := b.p[:m], b.g[:m], b.h[:m]
	for j := range m {
		if j < r || j >= n+r {
			p[j] = id
		} else {
			p[j] = line[j-r]
		}
	}
	for j := range m {
		if j%w == 0 {
			g[j] = p[j]
		} else {
			g[j] = op(g[j-1], p[j])
		}
	}
	for j := m - 1; j >= 0; j-- {
		if j%w == w-1 || j == m-1 {
			h[j] = p[j]
		} else {
			h[j] = op(h[j+1], p[j])
		}
	}
	for i := range n {
		out[i] = op(h[i], g[i+w-1])
	}
}
