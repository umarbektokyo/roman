package source

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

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
			pix := make([]float32, g.W*g.H)
			for i := range pix {
				pix[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
			}
			return Channel{Unit: g.Unit, Pix: pix}, g, nil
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

// Paths inside a level-3 coadd. UNVERIFIED until checked on a real file;
// docs/DATA_NOTES.md records what the real files contain.
const (
	mastDataPath = "roman.data"
	mastUnitPath = "roman.meta.unit"
)

// mastWCS reads a TAN approximation of the coadd's WCS from meta.wcsinfo.
func mastWCS(f *asdf.File, w, h int) (*wcs.TAN, error) {
	return nil, fmt.Errorf("coadd WCS not read yet: inspect a real file first (go run ./tools/asdfinfo -mast <product>)")
}
