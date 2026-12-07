// Package source defines where pixels come from. Every data origin (synthetic,
// ASDF files, plain press images, later MAST) is an adapter behind Source, so
// the pipeline and UI never know which one they're looking at.
package source

import (
	"context"
	"errors"
	"fmt"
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
	Label       string `json:"label,omitempty"` // honest one-line badge when Synthetic; empty = "synthetic data · not a real observation"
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
	out := []Dataset{}
	var errs []error
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.sources {
		ds, err := s.ListDatasets(ctx)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, d := range ds {
			r.owner[d.ID] = s
			out = append(out, d)
		}
	}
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
	frames := make([]*Frame, len(parts))
	n := float64(len(parts))
	for i, g := range parts {
		lo := float64(i) / n
		fr, err := s.Fetch(ctx, id, g, func(f float64, st string) { p(lo+f/n*0.95, fmt.Sprintf("%d of %d · %s", i+1, len(parts), st)) })
		if err != nil {
			return nil, fmt.Errorf("%s: %w", g, err)
		}
		frames[i] = fr
	}
	p(0.97, "joining regions")
	return Mosaic(frames)
}
