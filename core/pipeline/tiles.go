package pipeline

import (
	"encoding/binary"
	"math"
	"runtime"
	"sync"

	"github.com/umarbektokyo/roman/core/half"
)

// TileSize is the edge of a square tile in pixels.
const TileSize = 512

// Level is one pyramid level: every channel downsampled by 2^Z, stored the
// way tiles carry it: float16 of value/Scale, GapValue where there is no data.
// Half the memory of float32, and a tile is a plain copy.
type Level struct {
	Z    int
	W, H int
	Chan [][]uint16
}

// Pyramid holds all levels; Levels[0] is full resolution. Scales[c] is the
// channel's Stats.Scale: raw value = float16 value × Scales[c].
type Pyramid struct {
	Levels []Level
	Scales []float64
}

var gapHalf = half.From(GapValue)

// BuildPyramid halves the image until it fits in one tile (NaN-aware 2×2
// mean, computed in float32 and stored as float16). The float32 levels are
// temporary: once this returns, the caller may drop p's pixels.
func BuildPyramid(p *Prepared) *Pyramid {
	fr := p.Frame
	py := &Pyramid{Scales: make([]float64, len(fr.Channels))}
	for w, h, z := fr.W, fr.H, 0; ; z++ {
		py.Levels = append(py.Levels, Level{Z: z, W: w, H: h, Chan: make([][]uint16, len(fr.Channels))})
		if w <= TileSize && h <= TileSize {
			break
		}
		w, h = (w+1)/2, (h+1)/2
	}
	for c, ch := range fr.Channels {
		py.Scales[c] = 1
		if c < len(p.Stats) && p.Stats[c].Scale > 0 {
			py.Scales[c] = p.Stats[c].Scale
		}
		inv := float32(1 / py.Scales[c])
		cur := ch.Pix
		for i := range py.Levels {
			l := &py.Levels[i]
			l.Chan[c] = encodeHalf(cur, l.W, l.H, inv)
			if i+1 < len(py.Levels) {
				cur = halve(cur, l.W, l.H)
			}
		}
	}
	return py
}

func encodeHalf(src []float32, w, h int, inv float32) []uint16 {
	out := make([]uint16, w*h)
	parallelRows(h, func(y int) {
		for i := y * w; i < (y+1)*w; i++ {
			if v := src[i]; v == v {
				out[i] = half.From(max(v*inv, -6e4)) // keep real values clear of the gap marker
			} else {
				out[i] = gapHalf
			}
		}
	})
	return out
}

// halve is the NaN-aware 2×2 mean of a w×h plane.
func halve(src []float32, w, h int) []float32 {
	nw, nh := (w+1)/2, (h+1)/2
	dst := make([]float32, nw*nh)
	parallelRows(nh, func(y int) {
		for x := range nw {
			sum, n := float32(0), float32(0)
			for dy := range 2 {
				for dx := range 2 {
					sx, sy := 2*x+dx, 2*y+dy
					if sx < w && sy < h {
						if v := src[sy*w+sx]; v == v {
							sum += v
							n++
						}
					}
				}
			}
			if n == 0 {
				dst[y*nw+x] = float32(math.NaN())
			} else {
				dst[y*nw+x] = sum / n
			}
		}
	})
	return dst
}

// Bytes is the memory the pyramid holds.
func (py *Pyramid) Bytes() int64 {
	var b int64
	for _, l := range py.Levels {
		for _, c := range l.Chan {
			b += 2 * int64(len(c))
		}
	}
	return b
}

// Value is channel c at full-resolution pixel (x, y) in raw units, NaN for
// no data.
func (py *Pyramid) Value(c, x, y int) float64 {
	l := py.Levels[0]
	h := l.Chan[c][y*l.W+x]
	if h == gapHalf {
		return math.NaN()
	}
	return float64(half.To(h)) * py.Scales[c]
}

// Plane decodes channel c at full resolution into raw float32 (NaN for no
// data): for exports and the starless layer, which need every pixel. The
// result is not kept.
func (py *Pyramid) Plane(c int) []float32 {
	l := py.Levels[0]
	src := l.Chan[c]
	out := make([]float32, len(src))
	s := float32(py.Scales[c])
	parallelRows(l.H, func(y int) {
		for i := y * l.W; i < (y+1)*l.W; i++ {
			if h := src[i]; h == gapHalf {
				out[i] = float32(math.NaN())
			} else {
				out[i] = half.To(h) * s
			}
		}
	})
	return out
}

// GapValue marks "no data" in tiles. Not NaN: GPU drivers built with fast
// math (ANGLE on Metal) may compile isnan() away. Shaders treat < -1e4 as gap.
const GapValue = -65504

// Tile returns tile (tx, ty) of level z as little-endian float16,
// channel-major: C × TileSize × TileSize. Values are value/Scale; no data
// (and the area past the image edge) is GapValue.
func (py *Pyramid) Tile(z, tx, ty int) []byte {
	l := py.Levels[z]
	n := TileSize * TileSize
	out := make([]byte, 2*n*len(l.Chan))
	for c, src := range l.Chan {
		base := 2 * n * c
		for y := range TileSize {
			sy := ty*TileSize + y
			row := out[base+2*y*TileSize : base+2*(y+1)*TileSize]
			x0 := tx * TileSize
			k := 0
			if sy < l.H {
				for ; k < TileSize && x0+k < l.W; k++ {
					binary.LittleEndian.PutUint16(row[2*k:], src[sy*l.W+x0+k])
				}
			}
			for ; k < TileSize; k++ {
				binary.LittleEndian.PutUint16(row[2*k:], gapHalf)
			}
		}
	}
	return out
}

// Float16 converts with round-to-nearest-even; overflow clamps to ±65504.
func Float16(f float32) uint16 { return half.From(f) }

// HalfToFloat is the inverse of Float16.
func HalfToFloat(h uint16) float32 { return half.To(h) }

func parallelRows(h int, fn func(y int)) {
	var wg sync.WaitGroup
	n := runtime.GOMAXPROCS(0)
	for k := range n {
		wg.Go(func() {
			for y := k; y < h; y += n {
				fn(y)
			}
		})
	}
	wg.Wait()
}

// Q8 describes the 8-bit tile coding of one channel, in raw units:
// code 0 = no data; code c in 1..255 means v = Lo + K·sinh((c-1)/254 · A).
// asinh companding puts most codes near the sky, where the noise lives: the
// step there is ≈0.3σ, so quantization noise (step/√12 ≈ 0.08σ) adds well
// under 1% to the noise. Bright cores get ~4% relative steps, which the
// display stretch compresses anyway.
type Q8 struct {
	Lo float64 `json:"lo"`
	K  float64 `json:"k"`
	A  float64 `json:"a"`
}

// Q8For picks the coding from channel statistics.
func Q8For(st Stats) Q8 {
	lo := st.Median - 6*st.Sigma
	k := math.Max(st.Sigma, 1e-12)
	hi := math.Max(st.Max, lo+k)
	return Q8{Lo: lo, K: k, A: math.Asinh((hi - lo) / k)}
}

// Encode maps a value to its code (never 0 for real values).
func (q Q8) Encode(v float32) uint8 {
	if v != v {
		return 0
	}
	u := math.Asinh(math.Max(float64(v)-q.Lo, 0)/q.K) / q.A
	return uint8(1 + math.Round(math.Min(math.Max(u, 0), 1)*254))
}

// Decode is the inverse (what the shader does).
func (q Q8) Decode(c uint8) float64 {
	if c == 0 {
		return math.NaN()
	}
	return q.Lo + q.K*math.Sinh(float64(c-1)/254*q.A)
}

// Tile8 is Tile in 8-bit asinh coding: C × TileSize × TileSize bytes.
func (py *Pyramid) Tile8(z, tx, ty int, qs []Q8) []byte {
	l := py.Levels[z]
	n := TileSize * TileSize
	out := make([]byte, n*len(l.Chan))
	for c, src := range l.Chan {
		base := n * c
		s := float32(py.Scales[c])
		for y := range TileSize {
			sy := ty*TileSize + y
			if sy >= l.H {
				break
			}
			for x := range TileSize {
				sx := tx*TileSize + x
				if sx >= l.W {
					break
				}
				if h := src[sy*l.W+sx]; h != gapHalf {
					out[base+y*TileSize+x] = qs[c].Encode(half.To(h) * s)
				}
			}
		}
	}
	return out
}
