package fullres

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"math"
	"testing"

	"github.com/umarbektokyo/roman/core/export"
	"github.com/umarbektokyo/roman/core/pipeline"
	"github.com/umarbektokyo/roman/core/source"
	"github.com/umarbektokyo/roman/core/wcs"
)

// sky is a field of stars on a gradient, by position on the shared grid, so
// overlapping cells agree.
func sky(c int, x, y float64) float32 {
	v := 2 + 0.002*x + 0.001*y*float64(c+1)
	for sy := 7.0; sy < 400; sy += 23 {
		for sx := 5.0; sx < 400; sx += 29 {
			d2 := (x-sx)*(x-sx) + (y-sy)*(y-sy)
			v += 40 * float64(c+1) * math.Exp(-d2/3)
		}
	}
	return float32(v)
}

// TestRunMatchesServer renders a crop across four overlapping cells two
// ways: as the server does (cells cleaned, joined, prepared, rendered) and
// cell by cell as the browser does. The pictures must match.
func TestRunMatchesServer(t *testing.T) {
	const n, step = 150, 110
	filters := []string{"F087", "F146", "F213"}
	tan := func(cx, cy int) *wcs.TAN {
		return &wcs.TAN{CRVal: [2]float64{250, 36}, CD: [2][2]float64{{-3e-5, 0}, {0, 3e-5}},
			CRPix: [2]float64{1000 - float64(step*cx), 1000 - float64(step*cy)}}
	}
	planes := map[string][]float32{} // url → pixels
	var cells []source.FullResCell
	var frames []*source.Frame
	for cy := range 2 {
		for cx := range 2 {
			id := fmt.Sprintf("c%d%d", cx, cy)
			fc := source.FullResCell{ID: id, W: n, H: n, CRPix: tan(cx, cy).CRPix, Files: map[string]source.RemoteRef{}}
			fr := &source.Frame{W: n, H: n, WCS: tan(cx, cy), Region: source.Region{ID: id, Name: id}}
			for c, f := range filters {
				pix := make([]float32, n*n)
				for y := range n {
					for x := range n {
						pix[y*n+x] = sky(c, float64(x+step*cx), float64(y+step*cy))
					}
				}
				url := id + f
				planes[url] = pix
				fc.Files[f] = source.RemoteRef{URL: url, Size: 1}
				fr.Channels = append(fr.Channels, source.Channel{Filter: f, Pix: append([]float32(nil), pix...)})
			}
			source.CleanCell(fr)
			cells = append(cells, fc)
			frames = append(frames, fr)
		}
	}
	// the server's way
	mos, err := source.Mosaic(frames)
	if err != nil {
		t.Fatal(err)
	}
	prep := pipeline.Prepare(mos)
	par := pipeline.Auto(prep)
	par.Vignette, par.Stages.Vignette = 0.6, true
	crop := [4]float64{40, 30, 170, 150} // across all four cells
	par.Crop = &crop
	// Denoise and star removal measure the noise, which a single cell and the
	// joined frame measure differently; everything else must match
	par.Denoise = 0
	var want bytes.Buffer
	img := pipeline.Render(prep, par)
	if err := export.PNG(&want, export.RGB{W: img.W, H: img.H, Pix: img.Pix}, 8, nil); err != nil {
		t.Fatal(err)
	}
	// the browser's way
	plan := Plan{K: 1, Crop: [4]int{40, 30, 170, 150}, WCS: mos.WCS, Filters: filters, Cells: cells}
	for _, st := range prep.Stats {
		plan.Background = append(plan.Background, st.Background)
	}
	loads := 0
	load := func(_ context.Context, ref source.RemoteRef, _ source.Progress) (source.Channel, source.CellGeom, error) {
		loads++
		for _, c := range cells {
			for _, r := range c.Files {
				if r.URL == ref.URL {
					cx, cy := int(c.ID[1]-'0'), int(c.ID[2]-'0')
					return source.Channel{Pix: append([]float32(nil), planes[ref.URL]...)}, source.CellGeom{W: n, H: n, WCS: tan(cx, cy)}, nil
				}
			}
		}
		return source.Channel{}, source.CellGeom{}, fmt.Errorf("no %s", ref.URL)
	}
	var got bytes.Buffer
	if err := Run(context.Background(), plan, par, load, &got, func(float64, string) {}); err != nil {
		t.Fatal(err)
	}
	if loads != 4*len(filters) {
		t.Errorf("%d files loaded, want each of the 4 cells' %d once", loads, len(filters))
	}
	a, _ := png.Decode(bytes.NewReader(want.Bytes()))
	b, err := png.Decode(bytes.NewReader(got.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if a.Bounds() != b.Bounds() {
		t.Fatalf("size %v, want %v", b.Bounds(), a.Bounds())
	}
	off, worst := 0, 0
	for y := range img.H {
		for x := range img.W {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			for _, d := range []int{int(r1>>8) - int(r2>>8), int(g1>>8) - int(g2>>8), int(b1>>8) - int(b2>>8)} {
				d = max(d, -d)
				worst = max(worst, d)
				if d > 0 {
					off++
				}
			}
		}
	}
	// float32 rounding of the background plane in different pixel origins
	// may move a value across an 8-bit step, nothing more
	if worst > 1 || off > img.W*img.H*3/1000 {
		t.Fatalf("%d values differ, by up to %d", off, worst)
	}
}

func TestCheck(t *testing.T) {
	if Check(20000, 20000) != nil || Check(20001, 10) == nil || Check(15000, 30000) == nil {
		t.Fatal("limits")
	}
}
