package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/umarbektokyo/roman/core/asdf"
	"github.com/umarbektokyo/roman/core/color"
	"github.com/umarbektokyo/roman/core/wcs"
)

// ASDFDir serves datasets from Root/<dataset>/*.asdf, one file per detector
// and filter (the L2 "cal" layout). An optional dataset.json in each folder
// gives title, date, description, credit and synthetic.
//
// Assumptions, to be checked against real Roman files (see docs/DATA_NOTES.md):
//   - pixels at roman.data, flags at roman.dq
//   - filter at roman.meta.instrument.optical_element, else "F###" in the name
//   - detector at roman.meta.instrument.detector, else "WFI##" in the name
//   - pixel→sky from roman.meta.approx_wcs (our synthetic key); real gwcs is not read
type ASDFDir struct {
	Root string
	// Kind labels datasets from this folder ("asdf" or "synthetic").
	Kind string

	mu    sync.Mutex
	cache map[string]fileInfo // path → header info, keyed with mod time
}

type fileInfo struct {
	mod      int64
	path     string
	detector string
	filter   string
	w, h     int
	size     int64
	wcs      *wcs.TAN
	start    string
	unit     string
}

type datasetMeta struct {
	Title       string `json:"title"`
	Date        string `json:"date"`
	Description string `json:"description"`
	Credit      string `json:"credit"`
	Synthetic   bool   `json:"synthetic"`
}

var (
	reDetector = regexp.MustCompile(`WFI\d\d`)
	reFilter   = regexp.MustCompile(`F\d{3}`)
)

// MaskBits are DQ bits treated as "no data". 1 = DO_NOT_USE and 2048 = HOT
// in the JWST convention; Roman's bits are unverified.
const MaskBits = 1 | 2048

func (a *ASDFDir) ListDatasets(ctx context.Context) ([]Dataset, error) {
	entries, err := os.ReadDir(a.Root)
	if errors.Is(err, os.ErrNotExist) {
		return []Dataset{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Dataset{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		files, err := a.scan(e.Name())
		if err != nil || len(files) == 0 {
			continue
		}
		out = append(out, a.dataset(e.Name(), files))
	}
	return out, nil
}

func (a *ASDFDir) dataset(id string, files []fileInfo) Dataset {
	var m datasetMeta
	if b, err := os.ReadFile(filepath.Join(a.Root, id, "dataset.json")); err == nil {
		json.Unmarshal(b, &m)
	}
	d := Dataset{ID: id, Title: m.Title, Date: m.Date, Description: m.Description, Credit: m.Credit,
		Kind: a.Kind, Synthetic: m.Synthetic, Ready: true}
	if d.Title == "" {
		d.Title = id
	}
	if d.Date == "" && len(files) > 0 && len(files[0].start) >= 10 {
		d.Date = files[0].start[:10]
	}
	if d.Credit == "" {
		d.Credit = "NASA, STScI"
	}
	if d.Kind == "" {
		d.Kind = "asdf"
	}
	return d
}

// scan reads the YAML header of every .asdf in a dataset folder.
func (a *ASDFDir) scan(id string) ([]fileInfo, error) {
	dir := filepath.Join(a.Root, id)
	names, err := filepath.Glob(filepath.Join(dir, "*.asdf"))
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.cache == nil {
		a.cache = map[string]fileInfo{}
	}
	a.mu.Unlock()
	var out []fileInfo
	for _, p := range names {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		a.mu.Lock()
		fi, ok := a.cache[p]
		a.mu.Unlock()
		if !ok || fi.mod != st.ModTime().UnixNano() {
			fi, err = readInfo(p)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", filepath.Base(p), err)
			}
			fi.mod, fi.size = st.ModTime().UnixNano(), st.Size()
			a.mu.Lock()
			a.cache[p] = fi
			a.mu.Unlock()
		}
		out = append(out, fi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

// readHeader reads the YAML part only (up to the first block), so listing a
// folder of 64 MB files stays fast.
func readHeader(path string) (*asdf.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var buf bytes.Buffer
	chunk := make([]byte, 64<<10)
	for buf.Len() < 32<<20 {
		n, err := f.Read(chunk)
		buf.Write(chunk[:n])
		if i := bytes.Index(buf.Bytes(), []byte{0xd3, 'B', 'L', 'K'}); i >= 0 {
			return asdf.Parse(buf.Bytes()[:i])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return asdf.Parse(buf.Bytes())
}

func readInfo(path string) (fileInfo, error) {
	f, err := readHeader(path)
	if err != nil {
		return fileInfo{}, err
	}
	base := filepath.Base(path)
	fi := fileInfo{path: path}
	fi.detector = asdf.String(f.Tree, "roman.meta.instrument.detector")
	if fi.detector == "" {
		fi.detector = reDetector.FindString(base)
	}
	if fi.detector == "" {
		fi.detector = "WFI??"
	}
	fi.filter = asdf.String(f.Tree, "roman.meta.instrument.optical_element")
	if fi.filter == "" {
		fi.filter = reFilter.FindString(base)
	}
	if fi.filter == "" {
		return fi, errors.New("no filter in meta or file name")
	}
	fi.start = asdf.String(f.Tree, "roman.meta.exposure.start_time")
	data := asdf.Lookup(f.Tree, "roman.data")
	if data == nil || !asdf.IsNDArray(data) {
		return fi, errors.New("no roman.data ndarray")
	}
	if v := asdf.Lookup(data, "value"); v != nil {
		data = v
	}
	sh := asdf.Lookup(data, "shape")
	if sh == nil || len(sh.Content) != 2 {
		return fi, errors.New("roman.data is not 2-D")
	}
	fi.h, _ = strconv.Atoi(sh.Content[0].Value)
	fi.w, _ = strconv.Atoi(sh.Content[1].Value)
	fi.unit = asdf.String(f.Tree, "roman.meta.unit")
	if n := asdf.Lookup(f.Tree, "roman.meta.approx_wcs"); n != nil {
		var t wcs.TAN
		if err := n.Decode(&t); err == nil {
			fi.wcs = &t
		}
	}
	return fi, nil
}

func (a *ASDFDir) ListRegions(ctx context.Context, id string) ([]Region, error) {
	files, err := a.scan(id)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("dataset %q: %w", id, ErrNotFound)
	}
	return regionsFor(files), nil
}

type detGroup struct {
	name  string
	files []fileInfo // one per filter, wavelength order
	x, y  int        // placement in mosaic pixels
}

func groups(files []fileInfo) []*detGroup {
	byDet := map[string]*detGroup{}
	var order []string
	for _, f := range files {
		g := byDet[f.detector]
		if g == nil {
			g = &detGroup{name: f.detector}
			byDet[f.detector] = g
			order = append(order, f.detector)
		}
		g.files = append(g.files, f)
	}
	sort.Strings(order)
	out := make([]*detGroup, len(order))
	for i, n := range order {
		g := byDet[n]
		names := make([]string, len(g.files))
		for j, f := range g.files {
			names[j] = f.filter
		}
		sorted := make([]fileInfo, len(g.files))
		for j, k := range color.Order(names) {
			sorted[j] = g.files[k]
		}
		g.files = sorted
		out[i] = g
	}
	return out
}

// place computes detector offsets in a common pixel grid from each
// detector's WCS. It assumes all detectors share orientation and scale (true
// for our synthetic data, NOT for real L2 exposures, which need resampling).
// ok is false when any detector lacks a WCS.
func place(gs []*detGroup) (w, h int, ok bool) {
	ref := gs[0].files[0].wcs
	if ref == nil {
		return 0, 0, false
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	pos := make([][2]float64, len(gs))
	for i, g := range gs {
		t := g.files[0].wcs
		if t == nil {
			return 0, 0, false
		}
		ra, dec := t.PixToWorld(0, 0)
		x, y, okk := ref.WorldToPix(ra, dec)
		if !okk {
			return 0, 0, false
		}
		pos[i] = [2]float64{x, y}
		minX, minY = math.Min(minX, x), math.Min(minY, y)
		maxX = math.Max(maxX, x+float64(g.files[0].w))
		maxY = math.Max(maxY, y+float64(g.files[0].h))
	}
	for i, g := range gs {
		g.x = int(math.Round(pos[i][0] - minX))
		g.y = int(math.Round(pos[i][1] - minY))
	}
	return int(math.Round(maxX - minX)), int(math.Round(maxY - minY)), true
}

func regionsFor(files []fileInfo) []Region {
	gs := groups(files)
	mw, mh, placed := place(gs)
	out := []Region{}
	if placed && len(gs) > 1 {
		var total int64
		for _, f := range files {
			total += f.size
		}
		ref := gs[0].files[0].wcs.Shift(-float64(gs[0].x), -float64(gs[0].y))
		out = append(out, Region{ID: "mosaic", Name: "All detectors", Filters: filtersOf(gs[0]),
			Width: mw, Height: mh, Box: [4]float64{0, 0, 1, 1}, Bytes: total, Sky: Corners(&ref, mw, mh)})
	}
	for i, g := range gs {
		f0 := g.files[0]
		box := [4]float64{float64(i) / float64(len(gs)), 0, 1 / float64(len(gs)), 1}
		if placed {
			box = [4]float64{float64(g.x) / float64(mw), float64(g.y) / float64(mh),
				float64(f0.w) / float64(mw), float64(f0.h) / float64(mh)}
		}
		var size int64
		for _, f := range g.files {
			size += f.size
		}
		out = append(out, Region{ID: g.name, Name: "Detector " + strings.TrimPrefix(g.name, "WFI"),
			Filters: filtersOf(g), Width: f0.w, Height: f0.h, Box: box, Bytes: size, Sky: Corners(f0.wcs, f0.w, f0.h)})
	}
	return out
}

func filtersOf(g *detGroup) []string {
	out := make([]string, len(g.files))
	for i, f := range g.files {
		out[i] = f.filter
	}
	return out
}

func (a *ASDFDir) Fetch(ctx context.Context, id, regionID string, p Progress) (*Frame, error) {
	files, err := a.scan(id)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("dataset %q: %w", id, ErrNotFound)
	}
	gs := groups(files)
	place(gs)
	ds := a.dataset(id, files)
	var regions = regionsFor(files)
	var region *Region
	for i := range regions {
		if regions[i].ID == regionID {
			region = &regions[i]
		}
	}
	if region == nil {
		return nil, fmt.Errorf("region %q: %w", regionID, ErrNotFound)
	}
	use := gs
	if regionID != "mosaic" {
		for _, g := range gs {
			if g.name == regionID {
				use = []*detGroup{g}
				g.x, g.y = 0, 0
			}
		}
	}
	fr := &Frame{Dataset: ds, Region: *region, W: region.Width, H: region.Height, Notes: []string{}}
	if regionID == "mosaic" {
		fr.Notes = append(fr.Notes, "Detectors placed by WCS offset only (no rotation or distortion correction).")
	}
	filters := region.Filters
	for _, f := range filters {
		lam, _ := color.Wavelength(f)
		pix := make([]float32, fr.W*fr.H)
		for i := range pix {
			pix[i] = float32(math.NaN())
		}
		fr.Channels = append(fr.Channels, Channel{Filter: f, WavelengthUM: lam, Pix: pix})
	}
	total := len(use) * len(filters)
	done := 0
	for _, g := range use {
		for _, fi := range g.files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			ci := indexOf(filters, fi.filter)
			if ci < 0 {
				continue
			}
			p(float64(done)/float64(total), "reading "+filepath.Base(fi.path))
			if err := readInto(fi, fr.Channels[ci].Pix, fr.W, g.x, g.y); err != nil {
				return nil, fmt.Errorf("%s: %w", filepath.Base(fi.path), err)
			}
			fr.Channels[ci].Unit = fi.unit
			if fr.WCS == nil && fi.wcs != nil {
				t := fi.wcs.Shift(-float64(g.x), -float64(g.y))
				fr.WCS = &t
			}
			done++
		}
	}
	p(1, "read")
	return fr, nil
}

func readInto(fi fileInfo, dst []float32, stride, x0, y0 int) error {
	raw, err := os.ReadFile(fi.path)
	if err != nil {
		return err
	}
	f, err := asdf.Parse(raw)
	if err != nil {
		return err
	}
	arr, err := f.ReadArray("roman.data")
	if err != nil {
		return err
	}
	pix := arr.Float32()
	var dq []float32
	if asdf.Lookup(f.Tree, "roman.dq") != nil {
		if d, err := f.ReadArray("roman.dq"); err == nil && len(d.Float32()) == len(pix) {
			dq = d.Float32()
		}
	}
	for y := range fi.h {
		row := dst[(y0+y)*stride+x0:]
		for x := range fi.w {
			v := pix[y*fi.w+x]
			if dq != nil && uint32(dq[y*fi.w+x])&MaskBits != 0 {
				v = float32(math.NaN())
			}
			row[x] = v
		}
	}
	return nil
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}
