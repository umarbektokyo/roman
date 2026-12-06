package source

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg" // press images
	_ "image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Images serves plain PNG/JPEG files from Root as datasets, one per file
// (region "full"). These are press images: already stretched and colored, so
// frames are Prestretched with R, G, B channels in [0,1].
//
// Optional sidecar <file>.json: {"title","date","description","credit"}.
// TIFF is not decoded yet (needs golang.org/x/image/tiff); convert with
// `sips -s format png in.tif --out out.png` on macOS meanwhile.
type Images struct {
	Root string
}

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true}

func (s *Images) files() ([]string, error) {
	entries, err := os.ReadDir(s.Root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && imageExts[strings.ToLower(filepath.Ext(e.Name()))] {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func imageID(name string) string { return "img-" + strings.TrimSuffix(name, filepath.Ext(name)) }

func (s *Images) dataset(name string) Dataset {
	d := Dataset{ID: imageID(name), Title: strings.TrimSuffix(name, filepath.Ext(name)), Kind: "image", Ready: true,
		Credit: "NASA, STScI", Description: "Processed image file (already stretched and colored)."}
	if st, err := os.Stat(filepath.Join(s.Root, name)); err == nil {
		d.Date = st.ModTime().UTC().Format("2006-01-02")
	}
	var m datasetMeta
	if b, err := os.ReadFile(filepath.Join(s.Root, name+".json")); err == nil && json.Unmarshal(b, &m) == nil {
		if m.Title != "" {
			d.Title = m.Title
		}
		if m.Date != "" {
			d.Date = m.Date
		}
		if m.Description != "" {
			d.Description = m.Description
		}
		if m.Credit != "" {
			d.Credit = m.Credit
		}
		d.Synthetic = m.Synthetic
	}
	return d
}

func (s *Images) ListDatasets(ctx context.Context) ([]Dataset, error) {
	names, err := s.files()
	out := []Dataset{}
	for _, n := range names {
		out = append(out, s.dataset(n))
	}
	return out, err
}

func (s *Images) find(id string) (string, error) {
	names, err := s.files()
	if err != nil {
		return "", err
	}
	for _, n := range names {
		if imageID(n) == id {
			return n, nil
		}
	}
	return "", fmt.Errorf("image %q: %w", id, ErrNotFound)
}

func (s *Images) ListRegions(ctx context.Context, id string) ([]Region, error) {
	n, err := s.find(id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(s.Root, n))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	st, _ := f.Stat()
	return []Region{{ID: "full", Name: "Whole image", Filters: []string{"R", "G", "B"}, Width: cfg.Width, Height: cfg.Height,
		Box: [4]float64{0, 0, 1, 1}, Bytes: st.Size()}}, nil
}

func (s *Images) Fetch(ctx context.Context, id, region string, p Progress) (*Frame, error) {
	n, err := s.find(id)
	if err != nil {
		return nil, err
	}
	if region != "full" {
		return nil, fmt.Errorf("region %q: %w", region, ErrNotFound)
	}
	if p == nil {
		p = func(float64, string) {}
	}
	p(0.1, "decoding "+n)
	f, err := os.Open(filepath.Join(s.Root, n))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", n, err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ch := make([][]float32, 3)
	for i := range ch {
		ch[i] = make([]float32, w*h)
	}
	for y := range h {
		for x := range w {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := y*w + x
			ch[0][i], ch[1][i], ch[2][i] = float32(r)/65535, float32(g)/65535, float32(bl)/65535
		}
	}
	regs, _ := s.ListRegions(ctx, id)
	fr := &Frame{Dataset: s.dataset(n), Region: regs[0], W: w, H: h, Prestretched: true,
		Notes: []string{"Press image: already processed by its authors. Raw pixel values are not available, so the stretch starts as identity."}}
	for i, name := range []string{"R", "G", "B"} {
		fr.Channels = append(fr.Channels, Channel{Filter: name, WavelengthUM: []float64{0.65, 0.53, 0.45}[i], Unit: "display", Pix: ch[i]})
	}
	p(1, "decoded")
	return fr, nil
}
