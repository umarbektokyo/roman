package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/umarbektokyo/roman/core/export"
	"github.com/umarbektokyo/roman/core/pipeline"
	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/core/synth"
	"github.com/umarbektokyo/roman/core/wcs"
)

// Full API round trip: list → load (SSE) → tile → pixel → export.
func TestAPI(t *testing.T) {
	c := synth.DefaultConfig("nebula", 5)
	c.Cols, c.Rows, c.DetW, c.DetH, c.Gap = 2, 1, 300, 200, 12
	syn := source.NewSynthetic(t.TempDir())
	syn.Presets = []source.Preset{{ID: "t", Config: c, Meta: synth.Meta{Title: "T", Date: "2026-12-07", Credit: "fake", Synthetic: true}, Start: time.Unix(0, 0)}}
	ts := httptest.NewServer(New(&source.Images{Root: t.TempDir()}, syn))
	defer ts.Close()

	var ds []source.Dataset
	getJSON(t, ts.URL+"/api/datasets", &ds)
	if len(ds) != 1 || ds[0].ID != "t" || ds[0].Ready {
		t.Fatalf("datasets %+v", ds)
	}
	// empty image folder must still give [] not null
	if b := get(t, ts.URL+"/api/datasets"); !strings.HasPrefix(strings.TrimSpace(string(b)), "[") {
		t.Fatalf("datasets not a list: %s", b)
	}

	resp, err := http.Get(ts.URL + "/api/load?dataset=t&region=mosaic")
	if err != nil {
		t.Fatal(err)
	}
	var info FrameInfo
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<22)
	ev, progress := "", 0
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ") {
			ev = line[7:]
		}
		if strings.HasPrefix(line, "data: ") {
			switch ev {
			case "progress":
				progress++
			case "ready":
				json.Unmarshal([]byte(line[6:]), &info)
			case "fail":
				t.Fatal(line)
			}
		}
	}
	resp.Body.Close()
	if info.Key == "" || info.W != 612 || len(info.Channels) != 4 || progress == 0 {
		t.Fatalf("ready info %+v progress %d", info, progress)
	}
	if !info.Dataset.Synthetic || info.Notes == nil {
		t.Fatal("synthetic flag / notes")
	}

	tile := get(t, ts.URL+"/api/tile/"+info.Key+"/0/0/0")
	if len(tile) != 2*pipeline.TileSize*pipeline.TileSize*4 {
		t.Fatalf("tile %d bytes", len(tile))
	}
	if t8 := get(t, ts.URL+"/api/tile/"+info.Key+"/0/0/0?q=8"); len(t8) != pipeline.TileSize*pipeline.TileSize*4 || len(info.Q8) != 4 {
		t.Fatalf("q8 tile %d bytes, %d codings", len(t8), len(info.Q8))
	}
	if r, _ := http.Get(ts.URL + "/api/tile/" + info.Key + "/0/9/9"); r.StatusCode != 404 {
		t.Fatalf("out of range tile: %d", r.StatusCode)
	}

	var px struct {
		Values []struct{ Raw, Calibrated *float64 }
		HasWcs bool
		RAStr  string
	}
	getJSON(t, ts.URL+"/api/pixel/"+info.Key+"?x=10&y=10", &px)
	if len(px.Values) != 4 || px.Values[0].Raw == nil || !px.HasWcs || px.RAStr == "" {
		t.Fatalf("pixel %+v", px)
	}
	getJSON(t, ts.URL+"/api/pixel/"+info.Key+"?x=305&y=10", &px) // in the gap
	if px.Values[0].Raw != nil {
		t.Fatal("gap pixel should be null")
	}

	body, _ := json.Marshal(info.Auto)
	r, err := http.Post(ts.URL+"/api/export/"+info.Key+"?bits=8", "application/json", bytes.NewReader(body))
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("export %v %v", err, r.Status)
	}
	png, _ := io.ReadAll(r.Body)
	txt := export.ReadText(png)
	if txt["Credit"] != "fake" || !strings.Contains(txt["Disclaimer"], "SYNTHETIC") || txt["Recipe"] == "" {
		t.Fatalf("export metadata %v", txt)
	}
}

func get(t *testing.T, url string) []byte {
	t.Helper()
	r, err := http.Get(url)
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("GET %s: %v %v", url, err, r.Status)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return b
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	if err := json.Unmarshal(get(t, url), v); err != nil {
		t.Fatal(err)
	}
}

// A frame the server let go answers 410, never cached: a cached 410 kept the
// page from getting tiles back after it reopened the frame.
func TestGoneIsNotCached(t *testing.T) {
	ts := httptest.NewServer(New(&source.Images{Root: t.TempDir()}))
	defer ts.Close()
	for _, u := range []string{"/api/tile/nope~x/0/0/0", "/api/pixel/nope~x?x=1&y=1"} {
		r, err := http.Get(ts.URL + u)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusGone || r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d, Cache-Control %q", u, r.StatusCode, r.Header.Get("Cache-Control"))
		}
	}
}

// Forget lets go of a region's frames, alone or joined, and nothing else.
func TestForgetRegion(t *testing.T) {
	s := New()
	for _, k := range []string{"roman-orion~a", "roman-orion~a+b", "roman-orion~b", "roman-lmc~ab"} {
		s.frames[k] = &entry{}
	}
	s.Forget("a")
	got := []string{}
	for k := range s.frames {
		got = append(got, k)
	}
	slices.Sort(got)
	if strings.Join(got, " ") != "roman-lmc~ab roman-orion~b" {
		t.Fatal(got)
	}
}

// The full-resolution plan of a shrunk frame: crop, reference pixel and
// background plane scaled from shrunk to full-resolution pixels.
func TestFullResPlan(t *testing.T) {
	const k = 4
	fr := &source.Frame{W: 100, H: 80, FullRes: &source.FullRes{K: k, Regions: []string{"a", "b"}},
		WCS:      &wcs.TAN{CRPix: [2]float64{10, 20}, CD: [2][2]float64{{-4e-5, 0}, {0, 4e-5}}},
		Channels: []source.Channel{{Filter: "F087"}}}
	stats := []pipeline.Stats{{Background: [3]float64{5, 0.4, -0.2}}}
	crop := [4]float64{10, 5, 30, 20}
	plan, regions := fullResPlan(fr, stats, pipeline.Params{Crop: &crop})
	if plan.Crop != [4]int{40, 20, 120, 80} || len(regions) != 2 {
		t.Fatalf("crop %v regions %v", plan.Crop, regions)
	}
	// shrunk pixel (x, y) is the mean of full-res pixels x·k+i: the plane at
	// its centre must equal the shrunk plane there
	for _, p := range [][2]float64{{0, 0}, {13, 7}} {
		b, f := stats[0].Background, plan.Background[0]
		X, Y := p[0]*k+(k-1)/2.0, p[1]*k+(k-1)/2.0
		if got, want := f[0]+f[1]*X+f[2]*Y, b[0]+b[1]*p[0]+b[2]*p[1]; math.Abs(got-want) > 1e-9 {
			t.Fatalf("plane at %v: %v, want %v", p, got, want)
		}
		// and the same sky position
		ra1, de1 := fr.WCS.PixToWorld(p[0], p[1])
		ra2, de2 := plan.WCS.PixToWorld(X, Y)
		if math.Abs(ra1-ra2) > 1e-9 || math.Abs(de1-de2) > 1e-9 {
			t.Fatalf("sky at %v differs", p)
		}
	}
	cells := []source.FullResCell{
		{ID: "in", W: 50, H: 50, CRPix: [2]float64{plan.WCS.CRPix[0] - 30, plan.WCS.CRPix[1] - 10}},
		{ID: "out", W: 50, H: 50, CRPix: [2]float64{plan.WCS.CRPix[0] - 170, plan.WCS.CRPix[1]}},
	}
	if got := overlapping(plan, cells); len(got) != 1 || got[0].ID != "in" {
		t.Fatalf("overlapping %v", got)
	}
}
