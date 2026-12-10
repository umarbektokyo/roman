package source

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/umarbektokyo/roman/core/wcs"
)

// A cell already on disk opens at once even while downloads fill the queue;
// a cell that needs downloading says it is waiting instead of sitting silent.
func TestMASTCachedSkipsDownloadQueue(t *testing.T) {
	raw, _ := os.ReadFile("testdata/mast_roman_1083.json")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v0/invoke" {
			w.Write(raw)
			return
		}
		http.Error(w, "no", 401)
	}))
	defer ts.Close()
	m := &MAST{Root: t.TempDir(), API: ts.URL}
	ctx := context.Background()
	regs, err := m.ListRegions(ctx, "roman-orion")
	if err != nil || len(regs) < 2 {
		t.Fatalf("%v %d", err, len(regs))
	}
	ix, _ := m.load(ctx, "1083")
	// put the first cell "on disk": a small all-ones plane per filter
	c := ix.byID[regs[0].ID]
	const n = 32
	plane := make([]byte, n*n*4)
	for i := range n * n {
		binary.LittleEndian.PutUint32(plane[i*4:], math.Float32bits(1))
	}
	g, _ := json.Marshal(cellGeom{W: n, H: n, WCS: &wcs.TAN{CRVal: [2]float64{83.8, -5.4}, CD: [2][2]float64{{-3e-5, 0}, {0, 3e-5}}}})
	os.MkdirAll(filepath.Join(m.Root, "cells"), 0o755)
	for _, f := range c.Filters {
		base := filepath.Join(m.Root, "cells", c.ByFilt[f].ObsID+"_coadd")
		os.WriteFile(base+".f32", plane, 0o644)
		os.WriteFile(base+".json", g, 0o644)
	}
	if !m.cached(c) {
		t.Fatal("cell should count as cached")
	}
	// every download slot is taken
	m.dlOnce.Do(func() { m.dl = make(chan struct{}, maxDownloads) })
	for range maxDownloads {
		m.dl <- struct{}{}
	}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if fr, err := m.Fetch(tctx, "roman-orion", regs[0].ID, nil); err != nil || fr.W == 0 {
		t.Fatalf("cached cell blocked behind downloads: %v", err)
	}
	var mu sync.Mutex
	stages := []string{}
	qctx, qcancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer qcancel()
	_, err = m.Fetch(qctx, "roman-orion", regs[1].ID, func(_ float64, s string) { mu.Lock(); stages = append(stages, s); mu.Unlock() })
	if !errors.Is(err, context.DeadlineExceeded) || len(stages) == 0 || !strings.Contains(stages[0], "waiting") {
		t.Errorf("queued download: %v %q", err, stages)
	}
}
