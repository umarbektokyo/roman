package source

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// MaxCells is how many regions can be joined into one picture.
const MaxCells = 4

// maxMosaicPixels keeps a joined picture within memory (per channel).
const maxMosaicPixels = 64 << 20

// Mosaic joins frames that share one projection (same reference point, scale
// and orientation, as sky cells and survey blocks do) into one frame. Pixels
// where frames overlap are averaged; NaN marks no data.
func Mosaic(frames []*Frame) (*Frame, error) {
	if len(frames) == 0 {
		return nil, errors.New("mosaic: nothing to join")
	}
	ref := frames[0]
	if ref.WCS == nil {
		return nil, errors.New("mosaic: the regions have no WCS, so they can't be placed")
	}
	// offsets: pixel (0,0) of frame i sits at ref pixel (crpix_ref − crpix_i)
	ox := make([]int, len(frames))
	oy := make([]int, len(frames))
	minX, minY, maxX, maxY := 0, 0, 0, 0
	for i, f := range frames {
		w := f.WCS
		if w == nil || w.Proj != ref.WCS.Proj || w.CRVal != ref.WCS.CRVal || !closeCD(w.CD, ref.WCS.CD) {
			return nil, fmt.Errorf("mosaic: %s is on a different projection; pick neighbouring regions", f.Region.Name)
		}
		dx, dy := ref.WCS.CRPix[0]-w.CRPix[0], ref.WCS.CRPix[1]-w.CRPix[1]
		if math.Abs(dx-math.Round(dx)) > 0.01 || math.Abs(dy-math.Round(dy)) > 0.01 {
			return nil, fmt.Errorf("mosaic: %s is not on the same pixel grid", f.Region.Name)
		}
		if len(f.Channels) != len(ref.Channels) {
			return nil, fmt.Errorf("mosaic: %s has %d filters, %s has %d", f.Region.Name, len(f.Channels), ref.Region.Name, len(ref.Channels))
		}
		for c := range f.Channels {
			if f.Channels[c].Filter != ref.Channels[c].Filter {
				return nil, fmt.Errorf("mosaic: the regions have different filters (%s vs %s)", f.Channels[c].Filter, ref.Channels[c].Filter)
			}
		}
		ox[i], oy[i] = int(math.Round(dx)), int(math.Round(dy))
		minX, minY = min(minX, ox[i]), min(minY, oy[i])
		maxX, maxY = max(maxX, ox[i]+f.W), max(maxY, oy[i]+f.H)
	}
	W, H := maxX-minX, maxY-minY
	if W*H > maxMosaicPixels {
		return nil, fmt.Errorf("mosaic: %d × %d px is too large; pick fewer or closer regions", W, H)
	}
	out := &Frame{Dataset: ref.Dataset, W: W, H: H, Prestretched: ref.Prestretched}
	t := ref.WCS.Shift(float64(-minX), float64(-minY))
	out.WCS = &t
	ids, names := []string{}, []string{}
	var sky [][2]float64
	for _, f := range frames {
		ids = append(ids, f.Region.ID)
		names = append(names, f.Region.Name)
	}
	out.Region = Region{ID: strings.Join(ids, "+"), Name: fmt.Sprintf("%d regions joined", len(frames)),
		Filters: ref.Region.Filters, Width: W, Height: H, Box: [4]float64{0, 0, 1, 1}, Sky: Corners(out.WCS, W, H)}
	_ = sky
	out.Notes = append(out.Notes, "Joined from "+strings.Join(names, ", ")+"; overlaps are averaged.")
	cnt := make([]uint8, W*H)
	for c := range ref.Channels {
		sum := make([]float32, W*H)
		clear(cnt)
		for i, f := range frames {
			src := f.Channels[c].Pix
			for y := 0; y < f.H; y++ {
				row := (y+oy[i]-minY)*W + ox[i] - minX
				for x := 0; x < f.W; x++ {
					if v := src[y*f.W+x]; !math.IsNaN(float64(v)) {
						sum[row+x] += v
						cnt[row+x]++
					}
				}
			}
		}
		for k := range sum {
			if cnt[k] == 0 {
				sum[k] = float32(math.NaN())
			} else {
				sum[k] /= float32(cnt[k])
			}
		}
		ch := ref.Channels[c]
		ch.Pix = sum
		out.Channels = append(out.Channels, ch)
	}
	return out, nil
}

func closeCD(a, b [2][2]float64) bool {
	for i := range 2 {
		for j := range 2 {
			if math.Abs(a[i][j]-b[i][j]) > 1e-12+1e-9*math.Abs(b[i][j]) {
				return false
			}
		}
	}
	return true
}
