package source

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPlaneRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		pix  []float32
	}{
		{"bright nebula", []float32{150, 151.37, 300, 6e4, 2.5e5, -40, 0}},
		{"faint field", []float32{0.25, 0.2513, 0.24, 1e-3, -0.01, 3.7}},
		{"artifacts", []float32{-6e6, 210, 211, 1e5}},
		{"tiny units", []float32{1e-7, 2.5e-7, 3e-9}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := filepath.Join(t.TempDir(), "p")
			pix := append([]float32{float32(math.NaN())}, tc.pix...)
			want := append([]float32(nil), pix...)
			if err := savePlane(base, pix); err != nil {
				t.Fatal(err)
			}
			got, ok := loadPlane(base, len(pix))
			if !ok {
				t.Fatal("not loaded")
			}
			if got[0] == got[0] {
				t.Fatal("NaN must stay NaN")
			}
			maxAbs := 0.0
			for _, v := range want[1:] {
				maxAbs = math.Max(maxAbs, math.Abs(float64(v)))
			}
			for i := 1; i < len(want); i++ {
				if got[i] != pix[i] {
					t.Fatalf("%d: read %v, but save left %v in memory", i, got[i], pix[i])
				}
				// 11 significant bits; values more than 2^24 below the largest
				// lose relative precision, which no sky pixel needs
				tol := math.Max(math.Abs(float64(want[i]))/1024, maxAbs/(1<<24))
				if d := math.Abs(float64(got[i] - want[i])); d > tol {
					t.Errorf("%v came back %v (off by %v, allowed %v)", want[i], got[i], d, tol)
				}
			}
			if st, _ := os.Stat(base + ".f16"); st.Size() != int64(8+2*len(pix)) {
				t.Fatalf("file is %d bytes", st.Size())
			}
		})
	}
}

// Planes cached as float32 by earlier versions are converted once.
func TestPlaneMigratesF32(t *testing.T) {
	base := filepath.Join(t.TempDir(), "old")
	raw := make([]byte, 4*3)
	for i, v := range []float32{1, 2.5, 1000} {
		binary.LittleEndian.PutUint32(raw[4*i:], math.Float32bits(v))
	}
	os.WriteFile(base+".f32", raw, 0o644)
	if !hasPlane(base) {
		t.Fatal("old plane should count as cached")
	}
	got, ok := loadPlane(base, 3)
	if !ok || got[0] != 1 || got[1] != 2.5 || got[2] != 1000 {
		t.Fatalf("%v %v", got, ok)
	}
	if _, err := os.Stat(base + ".f32"); err == nil {
		t.Fatal("old file should be gone")
	}
	if _, err := os.Stat(base + ".f16"); err != nil {
		t.Fatal("new file missing")
	}
}

func TestTrimCacheLRU(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	plane := make([]float32, 46) // 100-byte files
	for i, name := range []string{"a", "b", "c", "d"} {
		base := filepath.Join(dir, name)
		savePlane(base, plane)
		os.WriteFile(base+".json", []byte("{}"), 0o644)
		at := now.Add(time.Duration(i-10) * time.Minute) // a is oldest
		os.Chtimes(base+".f16", at, at)
	}
	// a is oldest but in use; b and c go, d (newest) stays
	freed := trimCache(dir, 200, map[string]bool{"a": true})
	if freed != 200 {
		t.Fatalf("freed %d", freed)
	}
	for name, want := range map[string]bool{"a": true, "b": false, "c": false, "d": true} {
		if hasPlane(filepath.Join(dir, name)) != want {
			t.Errorf("%s kept = %v, want %v", name, !want, want)
		}
		if _, err := os.Stat(filepath.Join(dir, name+".json")); (err == nil) != want {
			t.Errorf("%s.json kept = %v, want %v", name, err == nil, want)
		}
	}
	if trimCache(dir, 200, nil) != 0 {
		t.Fatal("under the limit: nothing to remove")
	}
}
