package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The fixture is a real MAST response (program 1083, Orion), trimmed.
func TestMASTIndexFromRealResponse(t *testing.T) {
	raw, err := os.ReadFile("testdata/mast_roman_1083.json")
	if err != nil {
		t.Fatal(err)
	}
	ix, err := parseMASTIndex(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(ix.Cells) == 0 {
		t.Fatal("no cells")
	}
	c := ix.Cells[0]
	if !strings.HasPrefix(c.ID, "083m06x") || len(c.Sky) != 4 || len(c.Filters) == 0 {
		t.Errorf("cell %+v", c)
	}
	// wavelength order, longest exposure kept
	for i := 1; i < len(c.Filters); i++ {
		if c.Filters[i-1] >= c.Filters[i] {
			t.Errorf("filters not in wavelength order: %v", c.Filters)
		}
	}
	if d := mjdDate(ix.Newest); !strings.HasPrefix(d, "2026-") {
		t.Errorf("date %s", d)
	}
	if ra := c.Sky[0][0]; ra < 80 || ra > 88 {
		t.Errorf("Orion cell at RA %v", ra)
	}
}

func TestMASTListAndToken(t *testing.T) {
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
	ds, err := m.ListDatasets(context.Background())
	if err != nil || len(ds) != len(mastPrograms) || ds[0].Synthetic || ds[0].Date == "" {
		t.Fatalf("%v %+v", err, ds)
	}
	regs, err := m.ListRegions(context.Background(), "roman-orion")
	if err != nil || len(regs) == 0 || len(regs[0].Sky) != 4 {
		t.Fatalf("%v %d", err, len(regs))
	}
	if _, err := m.Fetch(context.Background(), "roman-orion", regs[0].ID, nil); err != ErrNeedToken && !strings.Contains(err.Error(), "MAST token") {
		t.Errorf("fetch without token: %v", err)
	}
	m.Token = func() string { return "x" }
	if _, err := m.Fetch(context.Background(), "roman-orion", regs[0].ID, nil); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("fetch with a bad token: %v", err)
	}
}
