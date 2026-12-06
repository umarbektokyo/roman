package source

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/umarbektokyo/roman/core/color"
	"github.com/umarbektokyo/roman/core/fits"
	"github.com/umarbektokyo/roman/core/wcs"
)

// OpenUniverse serves the OpenUniverse 2024 simulated Roman wide-area-survey
// coadds (IMCOM) from NASA/IPAC's public S3 bucket. They are simulations, so
// the dataset is marked Synthetic and labeled "simulated".
//
// Layout (see docs/DATA_NOTES.md): one FITS per filter and 2688² block,
// RomanWAS/images/coadds/<FILTER>/Row<row>/prod_<F>_<col>_<row>_map.fits, a
// 1×15×2688×2688 float32 cube whose layer 0 is the science image. Rows and
// columns 12–23 are in the preview. All filters share one pixel grid, so a
// block's five filters stack directly into a color image.
//
// Only layer 0 is downloaded, with an HTTP range request (≈29 MB per filter
// instead of 490 MB), then cached on disk as little-endian float32.
type OpenUniverse struct {
	Root   string // cache directory
	Base   string // bucket URL up to and including .../coadds
	Client *http.Client
	N      int        // block size in pixels; 0 = 2688 (tests use small blocks)
	mu     sync.Mutex // one download at a time: be polite to the bucket
}

// OpenUniverseBase is the public bucket path of the preview coadds.
const OpenUniverseBase = "https://nasa-irsa-simulations.s3.amazonaws.com/openuniverse2024/roman/preview/RomanWAS/images/coadds"

const ouID = "ou24-was"

// ouFilters: bucket folder name, standard Roman filter name.
var ouFilters = [][2]string{{"Y106", "F106"}, {"J129", "F129"}, {"H158", "F158"}, {"F184", "F184"}, {"K213", "F213"}}

const ouLo, ouHi, ouN = 12, 23, 2688

func (o *OpenUniverse) n() int {
	if o.N > 0 {
		return o.N
	}
	return ouN
}

func (o *OpenUniverse) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return http.DefaultClient
}

func (o *OpenUniverse) base() string {
	if o.Base != "" {
		return strings.TrimRight(o.Base, "/")
	}
	return OpenUniverseBase
}

func (o *OpenUniverse) dataset() Dataset {
	return Dataset{
		ID:    ouID,
		Title: "Simulated Roman wide-area survey",
		// release of the simulation (OpenUniverse et al. 2025, arXiv:2501.05632)
		Date: "2025-01-09",
		Description: "NASA's OpenUniverse 2024 simulation of what Roman's wide survey will see: thousands of galaxies " +
			"and stars in 5 filters, coadded on one grid. 144 blocks of 1.7′ each; the first open of a block downloads ~145 MB.",
		Credit:    "Simulated data: OpenUniverse 2024 (OpenUniverse et al. 2025), NASA/IPAC IRSA, doi:10.26131/IRSA569. Not a real observation.",
		Kind:      "simulation",
		Synthetic: true,
		Label:     "simulated · OpenUniverse 2024 · not a real observation",
	}
}

func (o *OpenUniverse) ListDatasets(ctx context.Context) ([]Dataset, error) {
	return []Dataset{o.dataset()}, nil
}

func ouRegionID(col, row int) string { return fmt.Sprintf("c%d-r%d", col, row) }

// parseOURegion validates an ID like "c12-r23" (this is also what keeps cache
// paths safe).
func parseOURegion(id string) (col, row int, ok bool) {
	c, r, found := strings.Cut(id, "-")
	if !found || !strings.HasPrefix(c, "c") || !strings.HasPrefix(r, "r") {
		return 0, 0, false
	}
	col, e1 := strconv.Atoi(c[1:])
	row, e2 := strconv.Atoi(r[1:])
	if e1 != nil || e2 != nil || col < ouLo || col > ouHi || row < ouLo || row > ouHi {
		return 0, 0, false
	}
	return col, row, true
}

func (o *OpenUniverse) ListRegions(ctx context.Context, datasetID string) ([]Region, error) {
	if datasetID != ouID {
		return nil, ErrNotFound
	}
	n := ouHi - ouLo + 1
	filters := make([]string, len(ouFilters))
	for i, f := range ouFilters {
		filters[i] = f[1]
	}
	out := make([]Region, 0, n*n)
	// north up, east left: higher rows are north (top), higher columns are west (right)
	for row := ouHi; row >= ouLo; row-- {
		for col := ouLo; col <= ouHi; col++ {
			out = append(out, Region{
				ID: ouRegionID(col, row), Name: fmt.Sprintf("block %d·%d", col, row), Filters: filters,
				Width: o.n(), Height: o.n(),
				Box:   [4]float64{float64(col-ouLo) / float64(n), float64(ouHi-row) / float64(n), 1 / float64(n), 1 / float64(n)},
				Bytes: int64(len(ouFilters)) * int64(o.n()) * int64(o.n()) * 4,
				Sky:   Corners(ouBlockWCS(col, row), ouN, ouN),
			})
		}
	}
	return out, nil
}

type ouCacheMeta struct {
	WCS  *wcs.TAN `json:"wcs"`
	Unit string   `json:"unit"`
}

func (o *OpenUniverse) Fetch(ctx context.Context, datasetID, regionID string, p Progress) (*Frame, error) {
	if p == nil {
		p = func(float64, string) {}
	}
	if datasetID != ouID {
		return nil, ErrNotFound
	}
	col, row, ok := parseOURegion(regionID)
	if !ok {
		return nil, ErrNotFound
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	dir := filepath.Join(o.Root, regionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	regions, _ := o.ListRegions(ctx, datasetID)
	var reg Region
	for _, r := range regions {
		if r.ID == regionID {
			reg = r
		}
	}
	N := o.n()
	fr := &Frame{Dataset: o.dataset(), Region: reg, W: N, H: N, Notes: []string{
		"Layer 0 (science) of the IMCOM coadd; 0.039″ pixels (oversampled from Roman's 0.11″).",
		"Units are e⁻ per (0.11″)² per exposure, as published.",
	}}
	nf := float64(len(ouFilters))
	for i, f := range ouFilters {
		lo := float64(i) / nf
		pix, meta, err := o.plane(ctx, dir, f[0], col, row, func(frac float64, stage string) { p(lo+frac/nf, stage) })
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f[1], err)
		}
		um, _ := color.Wavelength(f[1])
		fr.Channels = append(fr.Channels, Channel{Filter: f[1], WavelengthUM: um, Unit: meta.Unit, Pix: pix})
		if fr.WCS == nil {
			fr.WCS = meta.WCS
		}
	}
	p(1, "ready")
	return fr, nil
}

// plane returns one filter's science layer, top row first, from the cache or
// the bucket.
func (o *OpenUniverse) plane(ctx context.Context, dir, folder string, col, row int, p Progress) ([]float32, ouCacheMeta, error) {
	var meta ouCacheMeta
	N := o.n()
	bin, js := filepath.Join(dir, folder+".f32"), filepath.Join(dir, folder+".json")
	if raw, err := os.ReadFile(bin); err == nil && len(raw) == N*N*4 {
		if mj, err := os.ReadFile(js); err == nil && json.Unmarshal(mj, &meta) == nil {
			p(1, "cached "+folder)
			pix := make([]float32, N*N)
			for i := range pix {
				pix[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
			}
			return pix, meta, nil
		}
	}
	url := fmt.Sprintf("%s/%s/Row%d/prod_%c_%d_%d_map.fits", o.base(), folder, row, folder[0], col, row)
	p(0, "reading "+folder+" header")
	h, err := o.header(ctx, url)
	if err != nil {
		return nil, meta, err
	}
	bp, ax, err := h.Shape()
	if err != nil {
		return nil, meta, err
	}
	if bp != -32 || len(ax) < 3 || ax[0] != N || ax[1] != N {
		return nil, meta, fmt.Errorf("unexpected shape BITPIX=%d %v (want -32, %d×%d×layers)", bp, ax, N, N)
	}
	w, err := h.WCS()
	if err != nil {
		return nil, meta, err
	}
	n, _ := h.PlaneBytes()
	raw, err := o.get(ctx, url, h.Size, h.Size+n-1, func(f float64) {
		p(0.02+0.96*f, fmt.Sprintf("downloading %s · %.0f of %.0f MB", folder, f*float64(n)/1e6, float64(n)/1e6))
	})
	if err != nil {
		return nil, meta, err
	}
	pix, err := h.DecodePlane(raw)
	if err != nil {
		return nil, meta, err
	}
	meta = ouCacheMeta{WCS: fits.FlipY(pix, N, N, w), Unit: "e⁻/(0.11″)²/exposure"}
	// cache: raw little-endian float32 plus a small JSON
	out := make([]byte, len(pix)*4)
	for i, v := range pix {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(v))
	}
	mj, _ := json.Marshal(meta)
	if err := writeAtomic(js, mj); err != nil {
		return nil, meta, err
	}
	if err := writeAtomic(bin, out); err != nil {
		return nil, meta, err
	}
	return pix, meta, nil
}

// header fetches the primary header, growing the range until END is seen.
func (o *OpenUniverse) header(ctx context.Context, url string) (*fits.Header, error) {
	for blocks := 10; blocks <= 160; blocks *= 4 {
		raw, err := o.get(ctx, url, 0, int64(blocks*fits.Block)-1, nil)
		if err != nil {
			return nil, err
		}
		h, err := fits.ParseHeader(bytes.NewReader(raw), blocks)
		if errors.Is(err, fits.ErrNeedMore) {
			continue
		}
		return h, err
	}
	return nil, errors.New("FITS header longer than 160 blocks")
}

// get does one ranged GET (inclusive range), reporting progress as it reads.
func (o *OpenUniverse) get(ctx context.Context, url string, from, to int64, prog func(float64)) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
	req.Header.Set("User-Agent", "roman-photo/1")
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("GET %s: %s (want 206 Partial Content)", url, resp.Status)
	}
	want := to - from + 1
	buf := make([]byte, 0, want)
	chunk := make([]byte, 1<<20)
	for {
		n, err := resp.Body.Read(chunk)
		buf = append(buf, chunk[:n]...)
		if prog != nil && want > 0 {
			prog(float64(len(buf)) / float64(want))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	// a short read is fine for the header probe (prog == nil), not for data
	if prog != nil && int64(len(buf)) < want {
		return nil, fmt.Errorf("short read: %d of %d bytes", len(buf), want)
	}
	return buf, nil
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ouPitch: blocks of ouN px sit on a 2560 px pitch, all on one STG
// projection (see docs/DATA_NOTES.md).
const ouPitch = 2560

// ouBlockWCS is a block's WCS from the grid alone, before any download. It is
// in FITS orientation (y up); used for outlines, so the flip does not matter.
func ouBlockWCS(col, row int) *wcs.TAN {
	const cdelt = 1.0850694444444e-5
	return &wcs.TAN{Proj: "STG", CRVal: [2]float64{9.55, -44.1},
		CRPix: [2]float64{15424.5 - 1 - float64(ouPitch*(col-ouLo)), 15424.5 - 1 - float64(ouPitch*(row-ouLo))},
		CD:    [2][2]float64{{-cdelt, 0}, {0, cdelt}}}
}
