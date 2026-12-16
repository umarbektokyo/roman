package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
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
