package pipeline

import (
	"bytes"
	"context"
	"flag"
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/umarbektokyo/roman/core/export"
	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/core/synth"
)

var update = flag.Bool("update", false, "rewrite golden images")

func TestStretchFns(t *testing.T) {
	for _, k := range []string{"asinh", "log", "sqrt", "linear"} {
		for _, soft := range []float64{0.01, 0.1, 1} {
			if v := StretchFn(k, 0, soft); math.Abs(v) > 1e-12 {
				t.Errorf("%s(0)=%v", k, v)
			}
			if v := StretchFn(k, 1, soft); math.Abs(v-1) > 1e-12 {
				t.Errorf("%s(1)=%v", k, v)
			}
			prev := -1.0
			for x := 0.0; x <= 2; x += 0.01 {
				v := StretchFn(k, x, soft)
				if v < prev {
					t.Fatalf("%s not monotonic at %v", k, x)
				}
				prev = v
			}
		}
	}
}

func TestSolveSoft(t *testing.T) {
	for _, sky := range []float64{0.001, 0.005, 0.02} {
		b := SolveSoft(sky, SkyTarget)
		if got := StretchFn("asinh", sky, b); math.Abs(got-SkyTarget) > 1e-6 {
			t.Errorf("sky %v: β=%v gives %v", sky, b, got)
		}
	}
}

func TestBackgroundPlane(t *testing.T) {
	w, h := 400, 300
	pix := make([]float32, w*h)
	want := [3]float64{5, 0.01, -0.004}
	for y := range h {
		for x := range w {
			v := want[0] + want[1]*float64(x) + want[2]*float64(y)
			if (x*7+y*13)%97 == 0 { // "stars"
				v += 50
			}
			if x > 300 && y < 100 { // a "nebula" in one corner must not drag the fit
				v += 3
			}
			pix[y*w+x] = float32(v)
		}
	}
	got := FitBackground(pix, w, h)
	// slopes must be right; the offset may sit a little low because each
	// cell's sky is a low percentile (sources only ever add light)
	if math.Abs(got[1]-want[1]) > 1e-4 || math.Abs(got[2]-want[2]) > 1e-4 {
		t.Errorf("slopes %v want %v", got, want)
	}
	if d := got[0] - want[0]; d > 0.01 || d < -0.2 {
		t.Errorf("offset %v want ~%v", got[0], want[0])
	}
}

func TestFillHoles(t *testing.T) {
	w, h := 5, 5
	pix := make([]float32, w*h)
	for i := range pix {
		pix[i] = float32(i)
	}
	nan := float32(math.NaN())
	pix[12] = nan             // isolated: filled
	pix[0], pix[1] = nan, nan // edge: untouched
	FillHoles(pix, w, h)
	if isNaN(pix[12]) || pix[12] < 6 || pix[12] > 18 {
		t.Fatalf("hole not filled: %v", pix[12])
	}
	if !isNaN(pix[0]) {
		t.Fatal("edge changed")
	}
}

func TestFrameClamp(t *testing.T) {
	cases := []struct {
		crop *[4]float64
		want [4]int
	}{
		{nil, [4]int{0, 0, 100, 50}},
		{&[4]float64{10, 5, 20, 10}, [4]int{10, 5, 20, 10}},
		{&[4]float64{-30, -30, 500, 500}, [4]int{0, 0, 100, 50}},
		{&[4]float64{99.6, 49.6, 0, 0}, [4]int{99, 49, 1, 1}},
	}
	for _, c := range cases {
		x, y, w, h := Params{Crop: c.crop}.Frame(100, 50)
		if [4]int{x, y, w, h} != c.want {
			t.Errorf("%v: got %v want %v", c.crop, [4]int{x, y, w, h}, c.want)
		}
	}
}

func TestFloat16(t *testing.T) {
	for _, f := range []float32{0, 1, -2.5, 65504, 0.1, 6.1e-5, 3e-7, 1000.5} {
		g := HalfToFloat(Float16(f))
		if math.Abs(float64(g-f)) > math.Abs(float64(f))*1e-3+6e-8 {
			t.Errorf("%v -> %v", f, g)
		}
	}
	if HalfToFloat(Float16(1e9)) != 65504 {
		t.Error("overflow must clamp")
	}
	if g := HalfToFloat(Float16(float32(math.NaN()))); g == g {
		t.Error("NaN lost")
	}
}

func tinyFrame(t *testing.T) *source.Frame {
	c := synth.DefaultConfig("nebula", 11)
	c.Cols, c.Rows, c.DetW, c.DetH, c.Gap = 2, 1, 160, 120, 10
	s := source.NewSynthetic(t.TempDir())
	s.Presets = []source.Preset{{ID: "g", Config: c, Meta: synth.Meta{Title: "g", Synthetic: true}, Start: time.Unix(0, 0)}}
	fr, err := s.Fetch(context.Background(), "g", "mosaic", nil)
	if err != nil {
		t.Fatal(err)
	}
	return fr
}

func TestPyramid(t *testing.T) {
	fr := tinyFrame(t)
	p := Prepare(fr)
	fr.Channels[0].Pix[0] = 3 // known value
	p.Stats[0].Scale = 2
	py := BuildPyramid(p)
	if len(py.Levels) != 1 {
		t.Fatalf("%dx%d needs 1 level, got %d", fr.W, fr.H, len(py.Levels))
	}
	if v := py.Value(0, 0, 0); v != 3 {
		t.Fatalf("Value %v, want 3", v)
	}
	if pl := py.Plane(0); pl[0] != 3 {
		t.Fatalf("Plane %v, want 3", pl[0])
	}
	tile := py.Tile(0, 0, 0)
	if len(tile) != 2*TileSize*TileSize*4 {
		t.Fatal("tile size")
	}
	if v := HalfToFloat(uint16(tile[0]) | uint16(tile[1])<<8); v != 1.5 {
		t.Fatalf("scaled px %v", v)
	}
	last := 2 * (TileSize*TileSize - 1)
	if v := HalfToFloat(uint16(tile[last]) | uint16(tile[last+1])<<8); v != GapValue {
		t.Fatalf("outside image must be GapValue, got %v", v)
	}
}

// Golden image: the full pipeline with auto params on a fixed synthetic frame.
func TestGolden(t *testing.T) {
	fr := tinyFrame(t)
	p := Prepare(fr)
	par := Auto(p)
	img := Render(p, par)
	var buf bytes.Buffer
	if err := export.PNG(&buf, export.RGB{W: img.W, H: img.H, Pix: img.Pix}, 8, nil); err != nil {
		t.Fatal(err)
	}
	path := "testdata/golden_auto.png"
	if *update {
		os.WriteFile(path, buf.Bytes(), 0o644)
	}
	compare(t, path, buf.Bytes())

	// creative controls: crop, vignette, shadows
	cp := par
	cp.Crop = &[4]float64{40, 20, 200, 90}
	cp.Vignette, cp.Shadows = 0.6, 0.5
	img = Render(p, cp)
	if img.W != 200 || img.H != 90 {
		t.Fatalf("crop size %dx%d", img.W, img.H)
	}
	buf.Reset()
	export.PNG(&buf, export.RGB{W: img.W, H: img.H, Pix: img.Pix}, 8, nil)
	path = "testdata/golden_creative.png"
	if *update {
		os.WriteFile(path, buf.Bytes(), 0o644)
	}
	compare(t, path, buf.Bytes())

	// every stage off except stretch, mono: catches stage wiring mistakes
	par.Stages = Stages{Stretch: true}
	img = Render(p, par)
	buf.Reset()
	export.PNG(&buf, export.RGB{W: img.W, H: img.H, Pix: img.Pix}, 8, nil)
	path = "testdata/golden_mono_raw.png"
	if *update {
		os.WriteFile(path, buf.Bytes(), 0o644)
	}
	compare(t, path, buf.Bytes())
}

// compare allows ±2/255 per channel, and up to 0.1% of pixels beyond that
// (float order differences across CPUs).
func compare(t *testing.T, path string, got []byte) {
	t.Helper()
	wb, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./core/pipeline -update)", err)
	}
	a, _ := png.Decode(bytes.NewReader(wb))
	b, _ := png.Decode(bytes.NewReader(got))
	if a.Bounds() != b.Bounds() {
		t.Fatalf("%s: size %v vs %v", path, a.Bounds(), b.Bounds())
	}
	bad, total := 0, 0
	r := a.Bounds()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			for _, d := range []int{int(ar>>8) - int(br>>8), int(ag>>8) - int(bg>>8), int(ab>>8) - int(bb>>8)} {
				total++
				if d > 2 || d < -2 {
					bad++
				}
			}
		}
	}
	if float64(bad) > 0.001*float64(total) {
		t.Fatalf("%s: %d values differ by more than 2/255", path, bad)
	}
}

func TestQ8(t *testing.T) {
	st := Stats{Median: 0.5, Sigma: 0.1, Max: 5000}
	q := Q8For(st)
	if q.Encode(float32(math.NaN())) != 0 || q.Encode(-100) != 1 || q.Encode(1e9) != 255 {
		t.Fatal("ends")
	}
	// around the sky (median ± 5σ): steps well under the noise
	for _, v := range []float64{0, 0.5, 1} {
		c := q.Encode(float32(v))
		step := q.Decode(c+1) - q.Decode(c)
		if step > 0.6*st.Sigma {
			t.Errorf("step at %v is %v (σ=%v)", v, step, st.Sigma)
		}
		if math.Abs(q.Decode(c)-v) > step {
			t.Errorf("round trip %v -> %v", v, q.Decode(c))
		}
	}
	// bright: relative step under ~5%
	c := q.Encode(1000)
	if r := (q.Decode(c+1) - q.Decode(c)) / 1000; r > 0.05 {
		t.Errorf("relative step at 1000: %v", r)
	}
}
