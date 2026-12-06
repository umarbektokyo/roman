package pipeline

import (
	"encoding/binary"
	"math"
	"runtime"
	"sync"
)

// TileSize is the edge of a square tile in pixels.
const TileSize = 512

// Level is one pyramid level: every channel downsampled by 2^Z.
type Level struct {
	Z    int
	W, H int
	Chan [][]float32
}

// Pyramid holds all levels; Levels[0] is full resolution.
type Pyramid struct {
	Levels []Level
}

// BuildPyramid halves the image until it fits in one tile. NaN-aware 2×2 mean.
func BuildPyramid(p *Prepared) *Pyramid {
	fr := p.Frame
	l0 := Level{Z: 0, W: fr.W, H: fr.H}
	for _, c := range fr.Channels {
		l0.Chan = append(l0.Chan, c.Pix)
	}
	py := &Pyramid{Levels: []Level{l0}}
	for cur := l0; cur.W > TileSize || cur.H > TileSize; {
		nw, nh := (cur.W+1)/2, (cur.H+1)/2
		next := Level{Z: cur.Z + 1, W: nw, H: nh}
		for _, src := range cur.Chan {
			dst := make([]float32, nw*nh)
			parallelRows(nh, func(y int) {
				for x := range nw {
					sum, n := float32(0), float32(0)
					for dy := range 2 {
						for dx := range 2 {
							sx, sy := 2*x+dx, 2*y+dy
							if sx < cur.W && sy < cur.H {
								if v := src[sy*cur.W+sx]; v == v {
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
			next.Chan = append(next.Chan, dst)
		}
		py.Levels = append(py.Levels, next)
		cur = next
	}
	return py
}

// GapValue marks "no data" in tiles. Not NaN: GPU drivers built with fast
// math (ANGLE on Metal) may compile isnan() away. Shaders treat < -1e4 as gap.
const GapValue = -65504

// Tile encodes tile (tx, ty) of level z as little-endian float16, channel-major:
// C × TileSize × TileSize. Values are divided by scales[c]; no data is GapValue.
func (py *Pyramid) Tile(z, tx, ty int, scales []float64) []byte {
	l := py.Levels[z]
	n := TileSize * TileSize
	out := make([]byte, 2*n*len(l.Chan))
	for c, src := range l.Chan {
		inv := float32(1 / scales[c])
		base := 2 * n * c
		for y := range TileSize {
			sy := ty*TileSize + y
			for x := range TileSize {
				sx := tx*TileSize + x
				v := float32(GapValue)
				if sx < l.W && sy < l.H {
					if p := src[sy*l.W+sx]; p == p {
						v = max(p*inv, -6e4) // keep real values clear of the gap marker
					}
				}
				binary.LittleEndian.PutUint16(out[base+2*(y*TileSize+x):], Float16(v))
			}
		}
	}
	return out
}

// Float16 converts with round-to-nearest-even; overflow clamps to ±65504.
func Float16(f float32) uint16 {
	b := math.Float32bits(f)
	sign := uint16(b>>16) & 0x8000
	exp := int((b>>23)&0xff) - 127 + 15
	mant := b & 0x7fffff
	switch {
	case f != f:
		return 0x7e00
	case exp >= 31:
		return sign | 0x7bff // clamp, never Inf
	case exp <= 0:
		if exp < -10 {
			return sign
		}
		mant |= 0x800000
		shift := uint32(14 - exp)
		h := mant >> shift
		rem := mant & (1<<shift - 1)
		half := uint32(1) << (shift - 1)
		if rem > half || (rem == half && h&1 == 1) {
			h++
		}
		return sign | uint16(h)
	}
	h := uint32(exp)<<10 | mant>>13
	rem := mant & 0x1fff
	if rem > 0x1000 || (rem == 0x1000 && h&1 == 1) {
		h++
	}
	if h >= 0x7c00 {
		return sign | 0x7bff
	}
	return sign | uint16(h)
}

// HalfToFloat is the inverse of Float16 (for tests and pixel readout).
func HalfToFloat(h uint16) float32 {
	sign := uint32(h&0x8000) << 16
	exp := uint32(h>>10) & 0x1f
	mant := uint32(h & 0x3ff)
	switch {
	case exp == 0 && mant == 0:
		return math.Float32frombits(sign)
	case exp == 0:
		f := float32(mant) / 1024 * float32(math.Pow(2, -14))
		if sign != 0 {
			return -f
		}
		return f
	case exp == 31:
		if mant != 0 {
			return float32(math.NaN())
		}
		return math.Float32frombits(sign | 0x7f800000)
	}
	return math.Float32frombits(sign | (exp+127-15)<<23 | mant<<13)
}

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
				out[base+y*TileSize+x] = qs[c].Encode(src[sy*l.W+sx])
			}
		}
	}
	return out
}
