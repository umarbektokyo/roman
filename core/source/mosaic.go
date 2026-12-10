package source

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
)

// MaxCells is how many regions can be joined into one picture (a 3 × 3 block).
const MaxCells = 9

// maxMosaicPixels keeps a joined picture within memory (per channel).
const maxMosaicPixels = 64 << 20

// mosaicBudget is the size a joined picture aims for: past it, each region is
// binned as it arrives, so memory holds one full-size region at a time.
const mosaicBudget = 40 << 20

// binFactor is the smallest k for which n regions of px pixels, binned k × k,
// fit the budget.
func binFactor(n, px int) int {
	k := 1
	for n*px/(k*k) > mosaicBudget {
		k++
	}
	return k
}

// Bin averages k × k blocks of a frame (NaN ignored) on a grid shared by all
// regions of a mosaic: (ox, oy) is where the frame's pixel (0, 0) sits on that
// grid at full resolution, so binned frames still line up exactly.
func Bin(fr *Frame, k, ox, oy int) *Frame {
	if k <= 1 {
		return fr
	}
	fdiv := func(a int) int { // floor division, also for negative offsets
		if a >= 0 {
			return a / k
		}
		return -((-a + k - 1) / k)
	}
	bx0, by0 := fdiv(ox), fdiv(oy)
	W, H := fdiv(ox+fr.W-1)-bx0+1, fdiv(oy+fr.H-1)-by0+1
	out := *fr
	out.W, out.H = W, H
	out.Channels = make([]Channel, len(fr.Channels))
	var wg sync.WaitGroup
	for c := range fr.Channels {
		wg.Add(1)
		go func() {
			defer wg.Done()
			src := fr.Channels[c].Pix
			sum := make([]float32, W*H)
			cnt := make([]uint16, W*H)
			for y := range fr.H {
				row := (fdiv(y+oy) - by0) * W
				for x := range fr.W {
					if v := src[y*fr.W+x]; v == v {
						i := row + fdiv(x+ox) - bx0
						sum[i] += v
						cnt[i]++
					}
				}
			}
			for i := range sum {
				if cnt[i] == 0 {
					sum[i] = float32(math.NaN())
				} else {
					sum[i] /= float32(cnt[i])
				}
			}
			ch := fr.Channels[c]
			ch.Pix = sum
			out.Channels[c] = ch
		}()
	}
	wg.Wait()
	if fr.WCS != nil {
		t := *fr.WCS
		half := float64(k-1) / 2
		t.CRPix[0] = (t.CRPix[0] - (float64(bx0*k) + half - float64(ox))) / float64(k)
		t.CRPix[1] = (t.CRPix[1] - (float64(by0*k) + half - float64(oy))) / float64(k)
		for i := range 2 {
			for j := range 2 {
				t.CD[i][j] *= float64(k)
			}
		}
		out.WCS = &t
	}
	out.Region.Width, out.Region.Height = W, H
	return &out
}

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
	t := ref.WCS.Shift(float64(minX), float64(minY)) // result pixel (0,0) is ref pixel (minX, minY)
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
	out.Notes = append(append([]string{}, ref.Notes...), "Joined from "+strings.Join(names, ", ")+"; overlaps are averaged.")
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
