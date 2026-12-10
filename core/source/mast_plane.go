package source

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/umarbektokyo/roman/core/asdf"
	"github.com/umarbektokyo/roman/core/wcs"
)

type cellGeom struct {
	W, H int
	WCS  *wcs.TAN
	Unit string
}

// cellPlane returns one filter's science array for a sky cell, from the cache
// or from MAST (only the tree, the block headers and the data block are read).
func (m *MAST) cellPlane(ctx context.Context, product string, p Progress) (Channel, cellGeom, error) {
	var g cellGeom
	base := strings.TrimSuffix(product, ".asdf")
	bin, js := filepath.Join(m.Root, "cells", base+".f32"), filepath.Join(m.Root, "cells", base+".json")
	if mj, err := os.ReadFile(js); err == nil && json.Unmarshal(mj, &g) == nil {
		if raw, err := os.ReadFile(bin); err == nil && len(raw) == g.W*g.H*4 {
			p(1, "cached")
			return Channel{Unit: g.Unit, Pix: decodeF32(raw)}, g, nil
		}
	}
	// two jobs wanting the same file (a cell and a mosaic around it) share one download
	mu, _ := m.fileMu.LoadOrStore(product, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if mj, err := os.ReadFile(js); err == nil && json.Unmarshal(mj, &g) == nil {
		if raw, err := os.ReadFile(bin); err == nil && len(raw) == g.W*g.H*4 {
			p(1, "cached")
			return Channel{Unit: g.Unit, Pix: decodeF32(raw)}, g, nil
		}
	}
	p(0, "asking MAST for "+product)
	rf, err := m.OpenRemote(ctx, product)
	if err != nil {
		return Channel{}, g, err
	}
	f, err := asdf.Open(rf, rf.Size)
	if err != nil {
		return Channel{}, g, err
	}
	total := float64(rf.Size)
	rf.OnRead = func(n int64) {
		p(math.Min(0.98, float64(n)/math.Max(1, total/4)), fmt.Sprintf("downloading · %.0f MB", float64(n)/1e6))
	}
	arr, err := f.ReadArray(mastDataPath)
	if err != nil {
		return Channel{}, g, err
	}
	if len(arr.Shape) != 2 {
		return Channel{}, g, fmt.Errorf("%s: data shape %v, want 2-D", product, arr.Shape)
	}
	g.H, g.W = arr.Shape[0], arr.Shape[1]
	g.Unit = asdf.String(f.Tree, mastUnitPath)
	g.WCS, err = mastWCS(f, g.W, g.H)
	if err != nil {
		return Channel{}, g, err
	}
	pix := arr.Float32()
	g.WCS = turn180(pix, g.W, g.H, g.WCS)
	out := make([]byte, len(pix)*4)
	for i, v := range pix {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(v))
	}
	os.MkdirAll(filepath.Dir(bin), 0o755)
	mj, _ := json.Marshal(g)
	if err := writeAtomic(bin, out); err != nil {
		return Channel{}, g, err
	}
	if err := writeAtomic(js, mj); err != nil {
		return Channel{}, g, err
	}
	return Channel{Unit: g.Unit, Pix: pix}, g, nil
}

func decodeF32(raw []byte) []float32 {
	pix := make([]float32, len(raw)/4)
	for i := range pix {
		pix[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return pix
}

// Paths inside a level-3 coadd, as seen in real files (MAST, program 1083,
// romancal 1.0.2): roman.data is float32 [5000,5000], lz4-compressed.
// There is no meta.unit; the handbook gives MJy/sr for L3 mosaics.
const (
	mastDataPath = "roman.data"
	mastUnitPath = "roman.meta.unit" // absent in romancal 1.0.2; kept in case it appears
)

// mastWCS builds the sky-cell TAN projection from meta.wcsinfo, for the array
// as stored (row 0 south). Sky cells share one tangent point per projection
// region (ra_ref, dec_ref) with a reference pixel far outside the cell
// (x_ref, y_ref, 0-based). Checked on real files: the four corners match
// s_region to 1e-6 degrees. x grows with RA in the stored array, so the image is
// mirrored relative to the sky; the caller turns it 180 degrees.
func mastWCS(f *asdf.File, w, h int) (*wcs.TAN, error) {
	get := func(k string) (float64, error) {
		v, err := strconv.ParseFloat(asdf.String(f.Tree, "roman.meta.wcsinfo."+k), 64)
		if err != nil {
			return 0, fmt.Errorf("coadd WCS: meta.wcsinfo.%s missing", k)
		}
		return v, nil
	}
	var v [5]float64
	for i, k := range []string{"ra_ref", "dec_ref", "x_ref", "y_ref", "pixel_scale_ref"} {
		x, err := get(k)
		if err != nil {
			return nil, err
		}
		v[i] = x
	}
	if p := asdf.String(f.Tree, "roman.meta.wcsinfo.projection"); p != "" && p != "TAN" {
		return nil, fmt.Errorf("coadd WCS: projection %q, only TAN is known", p)
	}
	rot := 0.0 // orientation_ref, degrees; 0 in every file seen so far
	if o, err := get("orientation_ref"); err == nil {
		rot = o * math.Pi / 180
	}
	c, sn, sc := math.Cos(rot), math.Sin(rot), v[4]
	return &wcs.TAN{CRVal: [2]float64{v[0], v[1]}, CRPix: [2]float64{v[2], v[3]},
		CD: [2][2]float64{{sc * c, -sc * sn}, {sc * sn, sc * c}}}, nil
}

// turn180 rotates a stored coadd plane to north up, east left (in place), and
// returns the matching WCS.
func turn180(pix []float32, w, h int, t *wcs.TAN) *wcs.TAN {
	for i, j := 0, len(pix)-1; i < j; i, j = i+1, j-1 {
		pix[i], pix[j] = pix[j], pix[i]
	}
	if t == nil {
		return nil
	}
	f := *t
	f.CRPix = [2]float64{float64(w-1) - t.CRPix[0], float64(h-1) - t.CRPix[1]}
	for i := range 2 {
		for j := range 2 {
			f.CD[i][j] = -t.CD[i][j]
		}
	}
	return &f
}
