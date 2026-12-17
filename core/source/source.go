// Package source defines where pixels come from. Every data origin (synthetic,
// ASDF files, plain press images, later MAST) is an adapter behind Source, so
// the pipeline and UI never know which one they're looking at.
package source

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/umarbektokyo/roman/core/wcs"
)

// Dataset is one observation or product a person can pick (shown with its date).
type Dataset struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Date        string `json:"date"` // YYYY-MM-DD (UTC) of the observation
	Description string `json:"description"`
	Credit      string `json:"credit"`
	Kind        string `json:"kind"`            // "synthetic", "simulation", "asdf", "image"
	Synthetic   bool   `json:"synthetic"`       // not a real observation (ours or someone's simulation)
	Label       string `json:"label,omitempty"` // honest one-line badge when Synthetic; empty = "Synthetic data, not a real observation"
	Ready       bool   `json:"ready"`           // already local; Fetch won't download/generate
	Telescope   string `json:"telescope"`       // "roman" or "webb"; empty means roman
}

// Region is a part of a dataset that can be loaded on its own (a detector,
// a mosaic, a crop). Box places it on the dataset's footprint, in [0,1] units,
// so the picker can draw a map.
type Region struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Filters []string   `json:"filters"`
	Width   int        `json:"width"`
	Height  int        `json:"height"`
	Box     [4]float64 `json:"box"` // x, y, w, h
	Bytes   int64      `json:"bytes"`
	// Sky is the region's outline on the sky, corners as [RA, Dec] in degrees
	// (empty when the data has no WCS).
	Sky [][2]float64 `json:"sky,omitempty"`
	// Ready means the data is already on this server, so it opens in seconds
	// instead of downloading first.
	Ready bool `json:"ready,omitempty"`
	// Whole marks a picture of a whole program (many regions, shrunk).
	Whole bool `json:"whole,omitempty"`
}

// Corners returns the sky outline of a w × h image with this WCS.
func Corners(t *wcs.TAN, w, h int) [][2]float64 {
	if t == nil {
		return nil
	}
	out := make([][2]float64, 0, 4)
	for _, c := range [][2]float64{{-0.5, -0.5}, {float64(w) - 0.5, -0.5}, {float64(w) - 0.5, float64(h) - 0.5}, {-0.5, float64(h) - 0.5}} {
		ra, dec := t.PixToWorld(c[0], c[1])
		out = append(out, [2]float64{ra, dec})
	}
	return out
}

// Channel is one filter's image, row-major, NaN where there is no data.
type Channel struct {
	Filter       string    `json:"filter"`
	WavelengthUM float64   `json:"wavelengthUm"`
	Unit         string    `json:"unit"`
	Pix          []float32 `json:"-"`
}

// Frame is everything the pipeline needs.
type Frame struct {
	Dataset  Dataset   `json:"dataset"`
	Region   Region    `json:"region"`
	W        int       `json:"w"`
	H        int       `json:"h"`
	Channels []Channel `json:"channels"`
	WCS      *wcs.TAN  `json:"wcs,omitempty"`
	// Prestretched frames (press JPEGs/PNGs) are already display-ready: the
	// pipeline's defaults become identity instead of an astro stretch.
	Prestretched bool     `json:"prestretched"`
	Notes        []string `json:"notes"`
	// Pending: deeper data for this frame is being prepared (visits being
	// stacked). The source calls its OnDeeper hook when it is ready.
	Pending bool `json:"pending"`
	// FullRes is set when the frame was shrunk to fit (see FullRes).
	FullRes *FullRes `json:"-"`
}

// FullRes says a frame was shrunk to fit: K × K pixels became one. Regions
// are the parts it was made from, which a FullResSource can describe so a
// browser can fetch them itself and render them at full resolution.
type FullRes struct {
	K       int
	Regions []string
}

// FullResSource is a source whose regions a browser can download straight
// from the archive (see core/fullres).
type FullResSource interface {
	FullResCells(ctx context.Context, datasetID string, regions, filters []string) ([]FullResCell, error)
}

// FullResCell is one region at full resolution: its size and reference pixel
// in the frame's projection, and where each filter's file is.
type FullResCell struct {
	ID    string               `json:"id"`
	W     int                  `json:"w"`
	H     int                  `json:"h"`
	CRPix [2]float64           `json:"crpix"`
	Files map[string]RemoteRef `json:"files"` // by filter
	// Offset is subtracted from each filter after CleanCell: the sky level
	// that matched the cell to its neighbours in a whole-program mosaic.
	Offset map[string]float64 `json:"offset,omitempty"`
}

// RemoteRef is a file a browser may read with range requests.
type RemoteRef struct {
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

// CleanCell removes what a sky cell coadd gets wrong at bright stars, before
// anything else sees it: dark artifacts beside saturated stars and the holes
// of their cores. The server and the browser's full-resolution export both
// run it.
func CleanCell(fr *Frame) {
	var wg sync.WaitGroup
	for _, ch := range fr.Channels {
		wg.Add(1)
		go func() {
			defer wg.Done()
			DropNegative(ch.Pix, 20)            // artifacts beside saturated stars
			FillHoles(ch.Pix, fr.W, fr.H, 2000) // saturated star cores
		}()
	}
	wg.Wait()
	FillCovered(fr) // cores that run into a gap in one filter
}

// Progress reports fetch progress: fraction in [0,1] and a short stage label.
type Progress func(frac float64, stage string)

// Source is a place pixels come from.
type Source interface {
	ListDatasets(ctx context.Context) ([]Dataset, error)
	ListRegions(ctx context.Context, datasetID string) ([]Region, error)
	Fetch(ctx context.Context, datasetID, regionID string, p Progress) (*Frame, error)
}

// ErrNotFound is returned for unknown dataset or region IDs.
var ErrNotFound = errors.New("not found")

// Registry merges several sources. Dataset IDs must be unique across them.
type Registry struct {
	sources []Source
	mu      sync.Mutex
	owner   map[string]Source
}

// NewRegistry combines sources in order.
func NewRegistry(s ...Source) *Registry {
	return &Registry{sources: s, owner: map[string]Source{}}
}

// ListDatasets lists all datasets, newest date first. A failing source is
// skipped so one broken folder doesn't hide the rest; its error is returned
// alongside the datasets that did load.
func (r *Registry) ListDatasets(ctx context.Context) ([]Dataset, error) {
	// Sources are asked at the same time and without holding the lock: one
	// slow source (a network listing) must not hold up the others, or
	// region lists of datasets already known.
	lists := make([][]Dataset, len(r.sources))
	errs := make([]error, len(r.sources))
	var wg sync.WaitGroup
	for i, s := range r.sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lists[i], errs[i] = s.ListDatasets(ctx)
		}()
	}
	wg.Wait()
	out := []Dataset{}
	r.mu.Lock()
	for i, s := range r.sources {
		if errs[i] != nil {
			continue
		}
		for _, d := range lists[i] {
			r.owner[d.ID] = s
			out = append(out, d)
		}
	}
	r.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date > out[j].Date })
	return out, errors.Join(errs...)
}

func (r *Registry) find(ctx context.Context, id string) (Source, error) {
	r.mu.Lock()
	s, ok := r.owner[id]
	r.mu.Unlock()
	if ok {
		return s, nil
	}
	r.ListDatasets(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.owner[id]; ok {
		return s, nil
	}
	return nil, fmt.Errorf("dataset %q: %w", id, ErrNotFound)
}

// ListRegions delegates to the owning source.
func (r *Registry) ListRegions(ctx context.Context, id string) ([]Region, error) {
	s, err := r.find(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.ListRegions(ctx, id)
}

// FullResCells delegates to the owning source, if it can describe its files.
func (r *Registry) FullResCells(ctx context.Context, id string, regions, filters []string) ([]FullResCell, error) {
	s, err := r.find(ctx, id)
	if err != nil {
		return nil, err
	}
	fs, ok := s.(FullResSource)
	if !ok {
		return nil, errors.New("this data cannot be downloaded at full resolution in the browser")
	}
	return fs.FullResCells(ctx, id, regions, filters)
}

// Fetch delegates to the owning source.
func (r *Registry) Fetch(ctx context.Context, id, region string, p Progress) (*Frame, error) {
	s, err := r.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		p = func(float64, string) {}
	}
	parts := strings.Split(region, "+")
	if len(parts) == 1 {
		return s.Fetch(ctx, id, region, p)
	}
	if len(parts) > MaxCells {
		return nil, fmt.Errorf("at most %d regions at once", MaxCells)
	}
	for _, g := range parts {
		if strings.HasPrefix(g, wholePrefix) {
			return nil, errors.New("a whole program cannot be joined with other regions")
		}
	}
	frames := make([]*Frame, len(parts))
	n := float64(len(parts))
	k := 1
	var anchor [2]float64
	for i, g := range parts {
		lo := float64(i) / n
		fr, err := s.Fetch(ctx, id, g, func(f float64, st string) { p(lo+f/n*0.95, fmt.Sprintf("%d of %d · %s", i+1, len(parts), st)) })
		if err != nil {
			return nil, fmt.Errorf("%s: %w", g, err)
		}
		if fr.WCS != nil {
			if i == 0 {
				k, anchor = binFactor(len(parts), fr.W*fr.H), fr.WCS.CRPix
			}
			if k > 1 { // shrink now, so only one full-size region is in memory
				ox, oy := anchor[0]-fr.WCS.CRPix[0], anchor[1]-fr.WCS.CRPix[1]
				fr = Bin(fr, k, int(math.Round(ox)), int(math.Round(oy)))
				if i == 0 {
					fr.Notes = append(fr.Notes, fmt.Sprintf("Binned %d × %d so %d regions fit in one picture.", k, k, len(parts)))
				}
			}
		}
		frames[i] = fr
	}
	p(0.97, "joining regions")
	out, err := Mosaic(frames)
	if err == nil {
		for _, fr := range frames {
			out.Pending = out.Pending || fr.Pending
		}
		if k > 1 {
			out.FullRes = &FullRes{K: k, Regions: parts}
		}
	}
	return out, err
}

// CropToData trims a frame to the box where at least half its channels have
// data (finite, non-zero), plus a small margin. Real Roman sky cells are often
// only partly covered by a visit; the rest is NaN. Returns false if nothing is
// covered at all.
func CropToData(fr *Frame) bool {
	if fr.W == 0 || fr.H == 0 || len(fr.Channels) == 0 {
		return false
	}
	need := (len(fr.Channels) + 1) / 2
	x0, y0, x1, y1 := fr.W, fr.H, -1, -1
	for y := range fr.H {
		for x := range fr.W {
			n := 0
			for _, c := range fr.Channels {
				v := c.Pix[y*fr.W+x]
				if v == v && v != 0 && !math.IsInf(float64(v), 0) {
					n++
				}
			}
			if n >= need {
				x0, x1 = min(x0, x), max(x1, x)
				y0, y1 = min(y0, y), max(y1, y)
			}
		}
	}
	if x1 < 0 {
		return false
	}
	const margin = 8
	x0, y0 = max(0, x0-margin), max(0, y0-margin)
	x1, y1 = min(fr.W-1, x1+margin), min(fr.H-1, y1+margin)
	w, h := x1-x0+1, y1-y0+1
	if w == fr.W && h == fr.H {
		return true
	}
	for i, c := range fr.Channels {
		out := make([]float32, w*h)
		for y := range h {
			copy(out[y*w:(y+1)*w], c.Pix[(y0+y)*fr.W+x0:(y0+y)*fr.W+x0+w])
		}
		fr.Channels[i].Pix = out
	}
	if fr.WCS != nil {
		t := *fr.WCS
		t.CRPix[0] -= float64(x0)
		t.CRPix[1] -= float64(y0)
		fr.WCS = &t
		fr.Region.Sky = Corners(fr.WCS, w, h)
	}
	fr.W, fr.H = w, h
	fr.Region.Width, fr.Region.Height = w, h
	return true
}

// FillHoles fills small enclosed holes (NaN or exactly 0) in a plane with the
// brightest value on their rim. Real Roman coadds leave saturated star cores
// empty; drawn as black they look like dark pits in the brightest stars.
// Holes touching the border or larger than maxArea pixels (real coverage gaps)
// are left alone.
func FillHoles(pix []float32, w, h, maxArea int) int {
	bad := func(v float32) bool { return v != v || v == 0 }
	seen := make([]bool, len(pix))
	filled := 0
	stack, comp := []int{}, []int{}
	for start := range pix {
		if seen[start] || !bad(pix[start]) {
			continue
		}
		stack, comp = append(stack[:0], start), comp[:0]
		seen[start] = true
		edge, rim := false, float32(0)
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			comp = append(comp, i)
			x, y := i%w, i/w
			if x == 0 || y == 0 || x == w-1 || y == h-1 {
				edge = true
			}
			for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := x+d[0], y+d[1]
				if nx < 0 || ny < 0 || nx >= w || ny >= h {
					continue
				}
				j := ny*w + nx
				if !bad(pix[j]) {
					rim = max(rim, pix[j])
				} else if !seen[j] {
					seen[j] = true
					stack = append(stack, j)
				}
			}
		}
		if edge || len(comp) > maxArea || rim == 0 {
			continue
		}
		for _, i := range comp {
			pix[i] = rim
		}
		filled += len(comp)
	}
	return filled
}

// FillCovered fills a channel's empty pixels wherever at least half of the
// other channels have data, growing inward from the hole's edge with the
// brightest neighbour. It finishes what FillHoles cannot: a saturated core in
// one filter that runs into a coverage gap. Only holes up to coveredMax
// pixels are filled: a band one filter did not cover (common at the edge of
// a cell) is a real gap, and filling it would make up data (and took
// minutes on such cells). Pixels no filter covers stay empty.
func FillCovered(fr *Frame) {
	w, h, n := fr.W, fr.H, len(fr.Channels)
	ok := func(v float32) bool { return v == v && v != 0 }
	cov := make([]uint8, w*h)
	for _, c := range fr.Channels {
		for i, v := range c.Pix {
			if ok(v) {
				cov[i]++
			}
		}
	}
	mark := make([]bool, w*h)
	var stack, comp []int
	for _, c := range fr.Channels {
		hole := func(i int) bool { return !ok(c.Pix[i]) && int(cov[i])*2 >= n }
		clear(mark)
		var todo []int
		for start := range c.Pix {
			if mark[start] || !hole(start) {
				continue
			}
			// one hole, 4-connected; kept only if small
			comp, stack = comp[:0], append(stack[:0], start)
			mark[start] = true
			big := false
			for len(stack) > 0 {
				i := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if !big {
					comp = append(comp, i)
					big = len(comp) > coveredMax
				}
				x, y := i%w, i/w
				for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					nx, ny := x+d[0], y+d[1]
					if nx >= 0 && ny >= 0 && nx < w && ny < h {
						if j := ny*w + nx; !mark[j] && hole(j) {
							mark[j] = true
							stack = append(stack, j)
						}
					}
				}
			}
			if !big {
				todo = append(todo, comp...)
			}
		}
		for pass := 0; pass < 400 && len(todo) > 0; pass++ {
			var next, set []int
			var val []float32
			for _, i := range todo {
				x, y := i%w, i/w
				best := float32(0)
				for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					nx, ny := x+d[0], y+d[1]
					if nx >= 0 && ny >= 0 && nx < w && ny < h && ok(c.Pix[ny*w+nx]) {
						best = max(best, c.Pix[ny*w+nx])
					}
				}
				if best > 0 {
					set, val = append(set, i), append(val, best)
				} else {
					next = append(next, i)
				}
			}
			if len(set) == 0 {
				break
			}
			for k, i := range set {
				c.Pix[i] = val[k]
			}
			todo = next
		}
	}
}

// coveredMax is the largest hole FillCovered fills (a saturated star core
// is up to a few hundred pixels).
const coveredMax = 5000

// DropNegative marks pixels far below the sky as empty (NaN), so the hole
// filling repairs them. Real Roman coadds carry large negative artifacts beside
// saturated stars (down to -6e6 next to a sky of a few hundred); averaged into
// zoomed-out views they pull bright stars to black. The sky level and noise
// come from a sample: median and 1.4826·MAD. Returns how many were dropped.
func DropNegative(pix []float32, k float64) int {
	step := max(1, len(pix)/200000)
	s := make([]float64, 0, len(pix)/step+1)
	for i := 0; i < len(pix); i += step {
		if v := pix[i]; v == v && v != 0 {
			s = append(s, float64(v))
		}
	}
	if len(s) < 100 {
		return 0
	}
	sort.Float64s(s)
	med := s[len(s)/2]
	for i := range s {
		s[i] = math.Abs(s[i] - med)
	}
	sort.Float64s(s)
	sig := 1.4826 * s[len(s)/2]
	if sig <= 0 {
		return 0
	}
	cut := float32(med - k*sig)
	n := 0
	nan := float32(math.NaN())
	for i, v := range pix {
		if v < cut {
			pix[i] = nan
			n++
		}
	}
	return n
}
