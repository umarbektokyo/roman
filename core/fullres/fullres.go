// Package fullres renders a shrunk picture's crop at full resolution, cell by
// cell, straight from the archive's files. It runs in the browser
// (cmd/romanwasm): the person's own computer downloads the cells under the
// crop from NASA's public archive, so the server neither stores nor sends
// them. The steps are the server's, in the same code: each cell is read like
// any cell (source.ReadCoadd, source.CleanCell), prepared like any frame
// (pipeline.FillHoles, the frame's background plane, pipeline.Measure) and
// rendered with the same recipe (pipeline.RenderRect), with the vignette
// centred on the whole crop. Where cells overlap, each output pixel comes
// from the cell whose centre is nearest (the server's shrunk picture
// averages them instead).
package fullres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"runtime/debug"
	"slices"

	"github.com/umarbektokyo/roman/core/color"
	"github.com/umarbektokyo/roman/core/export"
	"github.com/umarbektokyo/roman/core/pipeline"
	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/core/wcs"
)

// Plan is what the server tells the browser about one export. Pixel
// coordinates are the frame's at full resolution: its shrunk pixel (x, y)
// covers full-resolution pixels x·K … x·K+K−1.
type Plan struct {
	K          int                  `json:"k"`
	Crop       [4]int               `json:"crop"` // output rectangle: x, y, w, h
	WCS        *wcs.TAN             `json:"wcs"`  // of the full-resolution frame
	Filters    []string             `json:"filters"`
	Background [][3]float64         `json:"bg"` // per filter: a + b·x + c·y, removed as the server did
	Cells      []source.FullResCell `json:"cells"`
	Meta       map[string]string    `json:"meta"`  // PNG text chunks
	Bytes      int64                `json:"bytes"` // download estimate
}

// Loader reads one filter of one cell.
type Loader func(ctx context.Context, ref source.RemoteRef, p source.Progress) (source.Channel, source.CellGeom, error)

// Limits on one export: the browser holds one band of output rows (3 bytes
// a pixel) and one cell (4 bytes a pixel per filter).
const (
	MaxWidth  = 20000
	MaxPixels = 400_000_000
)

// placed is a cell where it sits in the frame, and the part it owns.
type placed struct {
	source.FullResCell
	ox, oy         int // frame position of the cell's pixel (0, 0)
	x0, x1, y0, y1 int // owned part, frame px, clipped to the crop
}

// band is the rows of the crop owned by one row of the cell grid.
type band struct {
	y0, y1 int
	cells  []placed
}

// Layout places the cells, gives each the part of the crop nearest its
// centre, and drops those that own none. Cells sit on a regular grid (sky
// cells of one projection region do), so the owned parts are rectangles
// between the midpoints of neighbouring centres.
func Layout(plan Plan) ([]band, error) {
	if plan.WCS == nil {
		return nil, errors.New("plan has no WCS")
	}
	ps := make([]placed, 0, len(plan.Cells))
	for _, c := range plan.Cells {
		ps = append(ps, placed{FullResCell: c,
			ox: int(math.Round(plan.WCS.CRPix[0] - c.CRPix[0])), oy: int(math.Round(plan.WCS.CRPix[1] - c.CRPix[1]))})
	}
	lines := func(center func(p placed) float64, size func(p placed) int) []float64 {
		var cs []float64
		for _, p := range ps {
			cs = append(cs, center(p))
		}
		slices.Sort(cs)
		var out []float64
		for _, c := range cs {
			if len(out) == 0 || c-out[len(out)-1] > float64(size(ps[0]))/4 {
				out = append(out, c)
			}
		}
		return out
	}
	cx := func(p placed) float64 { return float64(p.ox) + float64(p.W)/2 }
	cy := func(p placed) float64 { return float64(p.oy) + float64(p.H)/2 }
	cols := lines(cx, func(p placed) int { return p.W })
	rows := lines(cy, func(p placed) int { return p.H })
	nearest := func(lines []float64, v float64) int {
		i := 0
		for j := range lines {
			if math.Abs(lines[j]-v) < math.Abs(lines[i]-v) {
				i = j
			}
		}
		return i
	}
	bound := func(lines []float64, i int) (lo, hi int) {
		lo, hi = math.MinInt32, math.MaxInt32
		if i > 0 {
			lo = int(math.Floor((lines[i-1] + lines[i]) / 2))
		}
		if i < len(lines)-1 {
			hi = int(math.Floor((lines[i] + lines[i+1]) / 2))
		}
		return lo, hi
	}
	cr := plan.Crop
	bands := make([]band, len(rows))
	for r := range rows {
		lo, hi := bound(rows, r)
		bands[r].y0, bands[r].y1 = max(lo, cr[1]), min(hi, cr[1]+cr[3])
	}
	for _, p := range ps {
		xl, xh := bound(cols, nearest(cols, cx(p)))
		b := &bands[nearest(rows, cy(p))]
		p.x0, p.x1 = max(xl, cr[0], p.ox), min(xh, cr[0]+cr[2], p.ox+p.W)
		p.y0, p.y1 = max(b.y0, p.oy), min(b.y1, p.oy+p.H)
		if p.x0 < p.x1 && p.y0 < p.y1 {
			b.cells = append(b.cells, p)
		}
	}
	out := bands[:0]
	for _, b := range bands {
		if b.y0 < b.y1 {
			slices.SortFunc(b.cells, func(a, c placed) int { return a.x0 - c.x0 })
			out = append(out, b)
		}
	}
	return out, nil
}

// Check says whether a crop can be exported at full resolution.
func Check(w, h int) error {
	if w > MaxWidth || w*h > MaxPixels {
		return fmt.Errorf("a full-resolution export is at most %d px wide and %d megapixels; this crop is %d × %d px. Crop tighter", MaxWidth, MaxPixels/1_000_000, w, h)
	}
	return nil
}

// Run renders the plan's crop with recipe par and writes it to w as an
// 8-bit PNG. Progress goes from 0 to 1.
func Run(ctx context.Context, plan Plan, par pipeline.Params, load Loader, w io.Writer, progress func(frac float64, stage string)) error {
	cr := plan.Crop
	if err := Check(cr[2], cr[3]); err != nil {
		return err
	}
	if len(par.Channels) != len(plan.Filters) || len(plan.Background) != len(plan.Filters) {
		return errors.New("the recipe does not match the plan's filters")
	}
	bands, err := Layout(plan)
	if err != nil {
		return err
	}
	total := 0
	for _, b := range bands {
		total += len(b.cells)
	}
	png, err := export.NewPNGStream(w, cr[2], cr[3], plan.Meta)
	if err != nil {
		return err
	}
	y, done := cr[1], 0
	var noise [][2]float64        // σ and median per filter, from the first cell
	black := func(to int) error { // rows no cell owns (outside the data)
		for ; y < to; y++ {
			if err := png.Rows8(make([]byte, 3*cr[2])); err != nil {
				return err
			}
		}
		return nil
	}
	for _, b := range bands {
		if err := black(b.y0); err != nil {
			return err
		}
		buf := make([]byte, 3*cr[2]*(b.y1-b.y0))
		for _, c := range b.cells {
			k := done
			say := func(f float64, s string) {
				progress((float64(k)+f)/float64(max(total, 1)), fmt.Sprintf("cell %d of %d · %s", k+1, total, s))
			}
			if err := renderCell(ctx, plan, par, c, load, buf, b.y0, &noise, say); err != nil {
				return fmt.Errorf("cell %s: %w", c.ID, err)
			}
			done++
			runtime.GC()
			debug.FreeOSMemory()
		}
		if err := png.Rows8(buf); err != nil {
			return err
		}
		y = b.y1
	}
	if err := black(cr[1] + cr[3]); err != nil {
		return err
	}
	progress(1, "done")
	return png.Close()
}

// renderCell loads one cell, prepares it as the server prepares a frame and
// renders the part it owns into band (rows from y0).
func renderCell(ctx context.Context, plan Plan, par pipeline.Params, c placed, load Loader, band []byte, y0 int, noise *[][2]float64, say func(float64, string)) error {
	n := len(plan.Filters)
	fr := &source.Frame{W: c.W, H: c.H}
	for i, f := range plan.Filters {
		ref, ok := c.Files[f]
		if !ok {
			return fmt.Errorf("no %s file", f)
		}
		ch, g, err := load(ctx, ref, func(fr float64, s string) { say(0.9*(float64(i)+fr)/float64(n), f+" · "+s) })
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		if g.W != c.W || g.H != c.H {
			return fmt.Errorf("%s is %d×%d, expected %d×%d", f, g.W, g.H, c.W, c.H)
		}
		if g.WCS != nil && math.Abs(g.WCS.CRPix[0]-c.CRPix[0]) > 0.01 {
			return fmt.Errorf("%s: reference pixel moved", f)
		}
		um, _ := color.Wavelength(f)
		ch.Filter, ch.WavelengthUM = f, um
		fr.Channels = append(fr.Channels, ch)
		fr.WCS = g.WCS
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	say(0.9, "rendering")
	source.CleanCell(fr)
	for i := range fr.Channels { // the sky offset the server matched this cell with
		if o := float32(c.Offset[plan.Filters[i]]); o != 0 {
			for j := range fr.Channels[i].Pix {
				fr.Channels[i].Pix[j] -= o
			}
		}
	}
	p := &pipeline.Prepared{Frame: fr, Stats: make([]pipeline.Stats, n)}
	for i := range fr.Channels {
		ch := &fr.Channels[i]
		pipeline.FillHoles(ch.Pix, fr.W, fr.H)
		pipeline.FillHoles(ch.Pix, fr.W, fr.H)
		b := plan.Background[i] // the frame's plane, in this cell's pixels
		bg := [3]float64{b[0] + b[1]*float64(c.ox) + b[2]*float64(c.oy), b[1], b[2]}
		pipeline.SubtractPlane(ch.Pix, fr.W, fr.H, bg)
		st := pipeline.Measure(ch.Pix)
		st.Filter, st.Background = ch.Filter, bg
		// denoise and star removal follow the noise and sky level: one
		// measurement for the whole export, so they cannot change at a
		// cell's edge
		if len(*noise) == n {
			st.Sigma, st.Median = (*noise)[i][0], (*noise)[i][1]
		}
		p.Stats[i] = st
	}
	if len(*noise) < n {
		for _, st := range p.Stats {
			*noise = append(*noise, [2]float64{st.Sigma, st.Median})
		}
	}
	cr := plan.Crop
	vf := [4]int{cr[0] - c.ox, cr[1] - c.oy, cr[2], cr[3]}
	const strip = 256 // rows rendered at a time
	for sy := c.y0; sy < c.y1; sy += strip {
		h := min(strip, c.y1-sy)
		img := pipeline.RenderRect(p, par, c.x0-c.ox, sy-c.oy, c.x1-c.x0, h, vf)
		for r := range h {
			dst := band[3*((sy-y0+r)*cr[2]+c.x0-cr[0]):]
			for i, v := range img.Pix[3*r*img.W : 3*(r+1)*img.W] {
				dst[i] = export.Quantize8(v)
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}
