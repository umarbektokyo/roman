// Package server is the HTTP API and static file host.
//
//	GET  /api/datasets                  []Dataset
//	GET  /api/datasets/{id}/regions     []Region
//	GET  /api/load?dataset=&region=     SSE: "progress" {frac,stage}… then "ready" FrameInfo or "fail" {error}
//	GET  /api/tile/{key}/{z}/{x}/{y}    float16 tile, channel-major (see pipeline.Tile); ?q=8 for 8-bit (pipeline.Tile8)
//	GET  /api/pixel/{key}?x=&y=         raw and calibrated values + RA/Dec
//	POST /api/export/{key}?bits=16      body: pipeline.Params → PNG with credit metadata
package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io/fs"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/umarbektokyo/roman/core/color"
	"github.com/umarbektokyo/roman/core/export"
	"github.com/umarbektokyo/roman/core/fullres"
	"github.com/umarbektokyo/roman/core/pipeline"
	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/core/wcs"
	"github.com/umarbektokyo/roman/social"
	"github.com/umarbektokyo/roman/web"
)

// Server serves the API and the embedded frontend.
type Server struct {
	mux *http.ServeMux
	reg *source.Registry

	mu      sync.Mutex
	frames  map[string]*entry
	loading map[string]*job
	keep    int64 // memory budget for prepared frames, bytes (the newest is always kept)
}

// entry is one loaded frame. Its pixels live only in the float16 pyramid:
// prep keeps the frame's metadata and statistics, with Pix dropped after
// loading. full() decodes float32 pixels again for the few things that need
// every pixel (exports, the starless layer) and nobody keeps them.
type entry struct {
	info    FrameInfo
	prep    *pipeline.Prepared
	pyr     *pipeline.Pyramid
	q8      []pipeline.Q8
	touched time.Time

	starOnce sync.Once
	starMu   sync.Mutex
	starPyr  *pipeline.Pyramid // tiles of the starless layer, built on first request
}

// full returns a temporary full-resolution float32 copy of the frame, with
// the starless layer attached when withStars is set.
func (e *entry) full(withStars bool) *pipeline.Prepared {
	fr := *e.prep.Frame
	fr.Channels = slices.Clone(fr.Channels)
	for c := range fr.Channels {
		fr.Channels[c].Pix = e.pyr.Plane(c)
	}
	p := &pipeline.Prepared{Frame: &fr, Stats: e.prep.Stats}
	if withStars {
		sp := e.stars()
		sl := make([][]float32, len(fr.Channels))
		for c := range sl {
			sl[c] = sp.Plane(c)
		}
		p.SetStarless(sl)
	}
	return p
}

// stars returns the starless pyramid, computing it the first time.
func (e *entry) stars() *pipeline.Pyramid {
	e.starOnce.Do(func() {
		t0 := time.Now()
		p := e.full(false)
		sl := p.Starless()
		cp := *p.Frame
		cp.Channels = slices.Clone(cp.Channels)
		for i := range cp.Channels {
			cp.Channels[i].Pix = sl[i]
		}
		py := pipeline.BuildPyramid(&pipeline.Prepared{Frame: &cp, Stats: e.prep.Stats})
		e.starMu.Lock()
		e.starPyr = py
		e.starMu.Unlock()
		log.Printf("starless layer for %s: r=%d px, %.0f ms", e.info.Key, pipeline.StarRadius(p), ms(time.Since(t0)))
		go debug.FreeOSMemory() // the float32 copies are garbage now
	})
	return e.starPyr
}

// bytes is the memory the entry holds.
func (e *entry) bytes() int64 {
	b := e.pyr.Bytes()
	e.starMu.Lock()
	if e.starPyr != nil {
		b += e.starPyr.Bytes()
	}
	e.starMu.Unlock()
	return b
}

type job struct {
	done   chan struct{}
	mu     sync.Mutex
	frac   float64
	stage  string
	err    error
	waking chan struct{} // closed and replaced on every progress update
}

// FrameInfo is what the browser needs to render a loaded region.
// epoch versions tile URLs, so browsers never keep tiles from an older build.
var epoch = time.Now().Unix()

type FrameInfo struct {
	Key          string             `json:"key"`
	Epoch        int64              `json:"epoch"` // server start: tile URLs change when the server (and its pipeline) does
	Dataset      source.Dataset     `json:"dataset"`
	Region       source.Region      `json:"region"`
	W            int                `json:"w"`
	H            int                `json:"h"`
	Channels     []source.Channel   `json:"channels"`
	Stats        []pipeline.Stats   `json:"stats"`
	Auto         pipeline.Params    `json:"auto"`
	Levels       []LevelInfo        `json:"levels"`
	TileSize     int                `json:"tileSize"`
	Scales       []float64          `json:"scales"`
	Q8           []pipeline.Q8      `json:"q8"` // 8-bit tile coding per channel (raw units)
	WCS          *wcs.TAN           `json:"wcs,omitempty"`
	Prestretched bool               `json:"prestretched"`
	Notes        []string           `json:"notes"`
	Deepening    bool               `json:"deepening"` // deeper data on the way: Forget lets this frame go when it is ready
	FullRes      int                `json:"fullRes"`   // K when the frame is shrunk K × K and the browser can export it at full resolution, else 0
	Moods        []color.Mood       `json:"moods"`
	Timing       map[string]float64 `json:"timing"`
}

// LevelInfo describes one pyramid level.
type LevelInfo struct {
	Z int `json:"z"`
	W int `json:"w"`
	H int `json:"h"`
}

// New builds a server over the given sources.
func New(sources ...source.Source) *Server {
	s := &Server{mux: http.NewServeMux(), reg: source.NewRegistry(sources...),
		frames: map[string]*entry{}, loading: map[string]*job{}, keep: 1 << 30}
	if gb, err := strconv.ParseFloat(os.Getenv("ROMAN_MEMORY_GB"), 64); err == nil && gb > 0 {
		s.keep = int64(gb * (1 << 30)) // opened frames kept in memory, so switching back is instant
	}
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
	static, _ := fs.Sub(web.FS, ".")
	files := http.FileServerFS(static)
	shell, _ := web.File("feed.html")
	s.mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/gallery":
			http.Redirect(w, r, "/top", http.StatusMovedPermanently)
			return
		case strings.HasPrefix(p, "/@") && !strings.Contains(p[2:], "/"):
			http.Redirect(w, r, "/u/"+p[2:], http.StatusMovedPermanently)
			return
		}
		if name := strings.TrimPrefix(path.Clean(p), "/"); name != "" && !strings.HasPrefix(p, "/api/") {
			if _, err := fs.Stat(static, name); err != nil && shell != nil {
				// unknown address: the site's own "not found" page, not Go's plain text
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache")
				w.WriteHeader(http.StatusNotFound)
				w.Write(shell)
				return
			}
		}
		// versioned URLs never change; anything else is checked on every load
		if r.URL.Query().Get("v") == web.Version {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if name := strings.TrimPrefix(path.Clean(p), "/"); strings.HasSuffix(name, ".wasm") && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			b, err := fs.ReadFile(static, name) // 12 MB, a quarter of that gzipped
			if err == nil {
				w.Header().Set("Content-Type", "application/wasm")
				w.Header().Set("Content-Encoding", "gzip")
				gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
				gz.Write(b)
				gz.Close()
				return
			}
		}
		if name := strings.TrimPrefix(path.Clean(p), "/"); web.Rewritten(name) {
			b, _ := web.File(name)
			w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
			w.Write(b)
			return
		}
		files.ServeHTTP(w, r)
	}))
	editor, _ := web.File("index.html")
	s.mux.HandleFunc("GET /develop", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(editor)
	})
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	s.mux.HandleFunc("GET /api/datasets", s.datasets)
	s.mux.HandleFunc("GET /api/datasets/{id}/regions", s.regions)
	s.mux.HandleFunc("GET /api/load", s.load)
	s.mux.HandleFunc("GET /api/tile/{key}/{z}/{x}/{y}", s.tile)
	s.mux.HandleFunc("GET /api/pixel/{key}", s.pixel)
	s.mux.HandleFunc("POST /api/export/{key}", s.export)
	s.mux.HandleFunc("POST /api/fullres/{key}", s.fullres)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Mux lets other services (sharing) add their routes.
func (s *Server) Mux() *http.ServeMux { return s.mux }

// RenderRecipe renders params at full resolution against a loaded frame, for
// sharing. The params are checked the same way as for export.
func (s *Server) RenderRecipe(key string, raw json.RawMessage) (*social.Rendered, error) {
	e := s.get(key)
	if e == nil {
		return nil, social.ErrNotLoaded
	}
	var par pipeline.Params
	if err := json.Unmarshal(raw, &par); err != nil {
		return nil, fmt.Errorf("bad params: %v", err)
	}
	if len(par.Channels) != len(e.prep.Frame.Channels) {
		return nil, errors.New("params do not match this frame's channels")
	}
	img := render(e, par)
	norm, _ := json.Marshal(par)
	fr := e.prep.Frame
	label := fr.Dataset.Label
	if fr.Dataset.Synthetic && label == "" {
		label = "Synthetic data, not a real observation"
	}
	return &social.Rendered{Img: export.RGB{W: img.W, H: img.H, Pix: img.Pix}, Dataset: fr.Dataset.ID,
		DatasetTitle: fr.Dataset.Title, Region: fr.Region.ID, RegionName: fr.Region.Name, Credit: fr.Dataset.Credit,
		Label: label, Params: norm}, nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	if errors.Is(err, source.ErrNotFound) {
		code = http.StatusNotFound
	}
	http.Error(w, err.Error(), code)
}

func (s *Server) datasets(w http.ResponseWriter, r *http.Request) {
	ds, err := s.reg.ListDatasets(r.Context())
	if err != nil {
		log.Printf("datasets: %v", err) // partial list still useful
	}
	writeJSON(w, ds)
}

func (s *Server) regions(w http.ResponseWriter, r *http.Request) {
	rs, err := s.reg.ListRegions(r.Context(), r.PathValue("id"))
	if err != nil {
		httpErr(w, err)
		return
	}
	writeJSON(w, rs)
}

func key(dataset, region string) string { return dataset + "~" + region }

// load streams progress as server-sent events while the region is fetched
// and prepared. Several tabs asking for the same region share one job.
func (s *Server) load(w http.ResponseWriter, r *http.Request) {
	ds, rg := r.URL.Query().Get("dataset"), r.URL.Query().Get("region")
	if ds == "" || rg == "" {
		http.Error(w, "dataset and region required", 400)
		return
	}
	k := key(ds, rg)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fl, _ := w.(http.Flusher)
	send := func(ev string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, b)
		if fl != nil {
			fl.Flush()
		}
	}

	s.mu.Lock()
	if e, ok := s.frames[k]; ok {
		e.touched = time.Now()
		s.mu.Unlock()
		send("ready", e.info)
		return
	}
	j, ok := s.loading[k]
	if !ok {
		j = &job{done: make(chan struct{}), waking: make(chan struct{})}
		s.loading[k] = j
		go s.run(k, ds, rg, j)
	}
	s.mu.Unlock()

	// At most a few progress events a second, and one at least every 15 s, so
	// proxies (Cloudflare) neither choke on the flood nor drop a quiet stream.
	// If the stream drops anyway, the page reconnects and joins this same job.
	var last time.Time
	for {
		if d := 250*time.Millisecond - time.Since(last); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		j.mu.Lock()
		frac, stage, wake := j.frac, j.stage, j.waking
		j.mu.Unlock()
		send("progress", map[string]any{"frac": frac, "stage": stage})
		last = time.Now()
		select {
		case <-time.After(15 * time.Second):
		case <-j.done:
			if j.err != nil {
				send("fail", map[string]string{"error": j.err.Error()})
				return
			}
			s.mu.Lock()
			e := s.frames[k]
			s.mu.Unlock()
			if e == nil {
				send("fail", map[string]string{"error": "evicted, retry"})
				return
			}
			send("ready", e.info)
			return
		case <-wake:
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) run(k, ds, rg string, j *job) {
	set := func(f float64, st string) {
		j.mu.Lock()
		j.frac, j.stage = f, st
		close(j.waking)
		j.waking = make(chan struct{})
		j.mu.Unlock()
	}
	defer func() {
		s.mu.Lock()
		delete(s.loading, k)
		s.mu.Unlock()
		close(j.done)
	}()
	t0 := time.Now()
	fr, err := s.reg.Fetch(context.Background(), ds, rg, func(f float64, st string) { set(0.8*f, st) })
	if err != nil {
		j.err = err
		return
	}
	t1 := time.Now()
	set(0.82, "removing sky background")
	p := pipeline.Prepare(fr)
	t2 := time.Now()
	set(0.92, "building zoom levels")
	py := pipeline.BuildPyramid(p)
	t3 := time.Now()
	q8 := make([]pipeline.Q8, len(p.Stats))
	for i, st := range p.Stats {
		q8[i] = pipeline.Q8For(st)
	}
	info := FrameInfo{Key: k, Epoch: epoch, Dataset: fr.Dataset, Region: fr.Region, W: fr.W, H: fr.H, Channels: fr.Channels,
		Stats: p.Stats, Auto: pipeline.Auto(p), TileSize: pipeline.TileSize, Scales: py.Scales, Q8: q8, WCS: fr.WCS,
		Prestretched: fr.Prestretched, Notes: fr.Notes, Deepening: fr.Pending, Moods: color.Moods, FullRes: fullResK(fr),
		Timing: map[string]float64{"fetch": ms(t1.Sub(t0)), "prepare": ms(t2.Sub(t1)), "pyramid": ms(t3.Sub(t2))}}
	if info.Notes == nil {
		info.Notes = []string{}
	}
	for _, l := range py.Levels {
		info.Levels = append(info.Levels, LevelInfo{l.Z, l.W, l.H})
	}
	for i := range fr.Channels {
		fr.Channels[i].Pix = nil // the pyramid has them now, in half the memory
	}
	s.mu.Lock()
	s.frames[k] = &entry{info: info, prep: p, pyr: py, q8: q8, touched: time.Now()}
	for len(s.frames) > 1 && s.memLocked() > s.keep { // evict least recently used
		var oldK string
		var old time.Time
		for kk, e := range s.frames {
			if oldK == "" || e.touched.Before(old) {
				oldK, old = kk, e.touched
			}
		}
		delete(s.frames, oldK)
	}
	s.mu.Unlock()
	// Loading left the float32 frame and the download as garbage. Without
	// this the Go runtime keeps that memory for minutes, so the process
	// looks twice as big as what it holds.
	go debug.FreeOSMemory()
	log.Printf("loaded %s: %dx%d×%d fetch %.0fms prepare %.0fms pyramid %.0fms", k, fr.W, fr.H, len(fr.Channels),
		info.Timing["fetch"], info.Timing["prepare"], info.Timing["pyramid"])
}

// memLocked is the bytes held by loaded frames: their float16 pyramids.
// Callers hold s.mu.
func (s *Server) memLocked() int64 {
	var b int64
	for _, e := range s.frames {
		b += e.bytes()
	}
	return b
}

// Forget lets go of every loaded frame made from region (alone or joined
// with others), because its source has better data now. Open pages get 410
// on their next request and reopen it, keeping their view and recipe.
func (s *Server) Forget(region string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.frames {
		_, rg, _ := strings.Cut(k, "~") // key is dataset~region, joined regions with "+"
		if slices.Contains(strings.Split(rg, "+"), region) {
			delete(s.frames, k)
			log.Printf("let %s go: deeper data is ready", k)
		}
	}
}

// Budget is the memory budget for loaded frames (ROMAN_MEMORY_GB).
func (s *Server) Budget() int64 { return s.keep }

// render renders at full resolution from a temporary float32 copy, and hands
// that copy's memory back once done.
func render(e *entry, par pipeline.Params) *pipeline.Image {
	img := pipeline.Render(e.full(par.Stages.Stars && par.Stars > 0), par)
	go debug.FreeOSMemory()
	return img
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (s *Server) get(k string) *entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.frames[k]
	if e != nil {
		e.touched = time.Now()
	}
	return e
}

func (s *Server) tile(w http.ResponseWriter, r *http.Request) {
	e := s.get(r.PathValue("key"))
	if e == nil {
		gone(w)
		return
	}
	z, err1 := strconv.Atoi(r.PathValue("z"))
	x, err2 := strconv.Atoi(r.PathValue("x"))
	y, err3 := strconv.Atoi(r.PathValue("y"))
	if err := errors.Join(err1, err2, err3); err != nil || z < 0 || z >= len(e.pyr.Levels) {
		http.Error(w, "bad tile", 400)
		return
	}
	py := e.pyr
	if r.URL.Query().Get("layer") == "s" {
		py = e.stars()
	}
	l := py.Levels[z]
	if x < 0 || y < 0 || x*pipeline.TileSize >= l.W || y*pipeline.TileSize >= l.H {
		http.Error(w, "tile out of range", 404)
		return
	}
	var b []byte
	if r.URL.Query().Get("q") == "8" {
		b = py.Tile8(z, x, y, e.q8)
	} else {
		b = py.Tile(z, x, y)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		gz.Write(b)
		gz.Close()
		return
	}
	w.Write(b)
}

func (s *Server) pixel(w http.ResponseWriter, r *http.Request) {
	e := s.get(r.PathValue("key"))
	if e == nil {
		gone(w)
		return
	}
	x, err1 := strconv.Atoi(r.URL.Query().Get("x"))
	y, err2 := strconv.Atoi(r.URL.Query().Get("y"))
	fr := e.prep.Frame
	if err1 != nil || err2 != nil || x < 0 || y < 0 || x >= fr.W || y >= fr.H {
		http.Error(w, "outside image", 400)
		return
	}
	type val struct {
		Filter     string   `json:"filter"`
		Raw        *float64 `json:"raw"`        // as read (sky included)
		Calibrated *float64 `json:"calibrated"` // sky plane removed
		Unit       string   `json:"unit"`
	}
	out := struct {
		X      int     `json:"x"`
		Y      int     `json:"y"`
		Values []val   `json:"values"`
		RA     float64 `json:"ra"`
		Dec    float64 `json:"dec"`
		RAStr  string  `json:"raStr"`
		DecStr string  `json:"decStr"`
		HasWCS bool    `json:"hasWcs"`
	}{X: x, Y: y, Values: []val{}}
	for c, ch := range fr.Channels {
		v := e.pyr.Value(c, x, y)
		vv := val{Filter: ch.Filter, Unit: ch.Unit}
		if !math.IsNaN(v) {
			b := e.prep.Stats[c].Background
			raw := v + b[0] + b[1]*float64(x) + b[2]*float64(y)
			vv.Raw, vv.Calibrated = &raw, &v
		}
		out.Values = append(out.Values, vv)
	}
	if fr.WCS != nil {
		out.HasWCS = true
		out.RA, out.Dec = fr.WCS.PixToWorld(float64(x), float64(y))
		out.RAStr, out.DecStr = wcs.FormatRA(out.RA), wcs.FormatDec(out.Dec)
	}
	writeJSON(w, out)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	e := s.get(r.PathValue("key"))
	if e == nil {
		gone(w)
		return
	}
	// Plain export: the body is the recipe. With ?plate=1 the body is
	// {params, plate (PNG, base64), x, y}: the image is mounted on the plate.
	var par pipeline.Params
	var req struct {
		Params pipeline.Params `json:"params"`
		Plate  []byte          `json:"plate"`
		X, Y   int
		Style  string `json:"style"`
	}
	withPlate := r.URL.Query().Get("plate") == "1"
	var err error
	if withPlate {
		err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&req)
		par = req.Params
	} else {
		err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&par)
	}
	if err != nil {
		http.Error(w, "bad params: "+err.Error(), 400)
		return
	}
	if len(par.Channels) != len(e.prep.Frame.Channels) {
		http.Error(w, "params do not match this frame's channels", 400)
		return
	}
	bits := 16
	if r.URL.Query().Get("bits") == "8" {
		bits = 8
	}
	img := render(e, par)
	fr := e.prep.Frame
	recipe, _ := json.Marshal(par)
	meta := map[string]string{
		"Title":    fr.Dataset.Title + " - " + fr.Region.Name,
		"Credit":   fr.Dataset.Credit,
		"Source":   fmt.Sprintf("dataset %s, region %s, filters %s", fr.Dataset.ID, fr.Region.ID, strings.Join(fr.Region.Filters, " ")),
		"Software": "roman (github.com/umarbektokyo/roman)",
		"Comment":  "Filters mapped to colors by wavelength (shortest = blue). Processing recipe in 'Recipe'.",
		"Recipe":   string(recipe),
	}
	if fr.Dataset.Synthetic {
		meta["Disclaimer"] = "SYNTHETIC DATA. Not a real observation by the Nancy Grace Roman Space Telescope."
	}
	if fr.WCS != nil {
		b, _ := json.Marshal(fr.WCS.FITSCards())
		meta["WCS"] = string(b)
	}
	out := export.RGB{W: img.W, H: img.H, Pix: img.Pix}
	if mx, _ := strconv.Atoi(r.URL.Query().Get("max")); mx > 0 && !withPlate {
		out = export.Fit(out, mx) // previews
	}
	if withPlate {
		pl, err := png.Decode(bytes.NewReader(req.Plate))
		if err != nil {
			http.Error(w, "bad plate: "+err.Error(), 400)
			return
		}
		if out, err = export.Mount(pl, out, req.X, req.Y); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		meta["Plate"] = fmt.Sprintf("%s: image at x=%d y=%d, %d x %d px, pixels unaltered; the rest is an information plate", req.Style, req.X, req.Y, img.W, img.H)
	}
	var buf bytes.Buffer
	if err := export.PNG(&buf, out, bits, meta); err != nil {
		httpErr(w, err)
		return
	}
	defer func() { go debug.FreeOSMemory() }() // the image and the PNG are garbage once sent
	name := strings.NewReplacer("~", "_", "/", "_").Replace(e.info.Key)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="roman_%s_%dbit.png"`, filepath.Base(name), bits))
	w.Write(buf.Bytes())
}

func fullResK(fr *source.Frame) int {
	if fr.FullRes == nil || fr.FullRes.K < 2 || fr.WCS == nil {
		return 0
	}
	return fr.FullRes.K
}

// fullres answers with the plan for exporting the recipe's crop at full
// resolution in the browser (core/fullres): where each cell under it is in
// NASA's archive and how to render it like this frame. The server sends
// no pixels.
func (s *Server) fullres(w http.ResponseWriter, r *http.Request) {
	e := s.get(r.PathValue("key"))
	if e == nil {
		gone(w)
		return
	}
	fr := e.prep.Frame
	if fullResK(fr) == 0 {
		http.Error(w, "this picture is already at full resolution: use the normal export", 400)
		return
	}
	var par pipeline.Params
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&par); err != nil {
		http.Error(w, "bad params: "+err.Error(), 400)
		return
	}
	if len(par.Channels) != len(fr.Channels) {
		http.Error(w, "params do not match this frame's channels", 400)
		return
	}
	plan, regions := fullResPlan(fr, e.prep.Stats, par)
	if err := fullres.Check(plan.Crop[2], plan.Crop[3]); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	cells, err := s.reg.FullResCells(ctx, fr.Dataset.ID, regions, plan.Filters)
	if err != nil {
		httpErr(w, err)
		return
	}
	plan.Cells = overlapping(plan, cells)
	for _, c := range plan.Cells {
		for _, f := range c.Files {
			// only the science array is read: about a quarter of a coadd file
			// (M13 249p38x29y64 F087: 115 of 505 MB)
			plan.Bytes += f.Size / 4
		}
	}
	recipe, _ := json.Marshal(par)
	plan.Meta = map[string]string{
		"Title":      fr.Dataset.Title + " - " + fr.Region.Name + " (full resolution)",
		"Credit":     fr.Dataset.Credit,
		"Source":     fmt.Sprintf("dataset %s, region %s, filters %s; full resolution: %d sky cells read from NASA's archive (MAST) in the browser", fr.Dataset.ID, fr.Region.ID, strings.Join(fr.Region.Filters, " "), len(plan.Cells)),
		"Software":   "roman (github.com/umarbektokyo/roman)",
		"Comment":    fmt.Sprintf("Filters mapped to colors by wavelength (shortest = blue). Processing recipe in 'Recipe', for the picture shrunk %d x %d; rendered here at full resolution.", plan.K, plan.K),
		"Recipe":     string(recipe),
		"Resolution": "full",
	}
	t := plan.WCS.Shift(float64(plan.Crop[0]), float64(plan.Crop[1]))
	b, _ := json.Marshal(t.FITSCards())
	plan.Meta["WCS"] = string(b)
	writeJSON(w, plan)
}

// fullResPlan maps a shrunk frame's crop, WCS and background planes to full
// resolution: shrunk pixel x covers full-resolution pixels x·K … x·K+K−1, so
// its centre is x·K + (K−1)/2.
func fullResPlan(fr *source.Frame, stats []pipeline.Stats, par pipeline.Params) (fullres.Plan, []string) {
	k := fr.FullRes.K
	x0, y0, fw, fh := par.Frame(fr.W, fr.H)
	plan := fullres.Plan{K: k, Crop: [4]int{x0 * k, y0 * k, fw * k, fh * k}}
	half := float64(k-1) / 2
	t := *fr.WCS
	t.CRPix = [2]float64{t.CRPix[0]*float64(k) + half, t.CRPix[1]*float64(k) + half}
	for i := range 2 {
		for j := range 2 {
			t.CD[i][j] /= float64(k)
		}
	}
	plan.WCS = &t
	for i, ch := range fr.Channels {
		plan.Filters = append(plan.Filters, ch.Filter)
		b := stats[i].Background
		kf := float64(k)
		plan.Background = append(plan.Background, [3]float64{b[0] - (b[1]+b[2])*half/kf, b[1] / kf, b[2] / kf})
	}
	return plan, fr.FullRes.Regions
}

// overlapping keeps the cells that reach into the plan's crop.
func overlapping(plan fullres.Plan, cells []source.FullResCell) []source.FullResCell {
	out := []source.FullResCell{}
	cr := plan.Crop
	for _, c := range cells {
		ox := int(math.Round(plan.WCS.CRPix[0] - c.CRPix[0]))
		oy := int(math.Round(plan.WCS.CRPix[1] - c.CRPix[1]))
		if ox < cr[0]+cr[2] && ox+c.W > cr[0] && oy < cr[1]+cr[3] && oy+c.H > cr[1] {
			out = append(out, c)
		}
	}
	return out
}

// gone answers for a frame the server no longer holds. A 410 is cacheable by
// default, and a cached one would keep the page from ever getting the frame
// back after it reopens it, so it says no-store.
func gone(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "frame not loaded", http.StatusGone)
}
