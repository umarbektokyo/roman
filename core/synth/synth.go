// Package synth makes a believable, fully fake Roman-like multi-filter field:
// stars with a realistic magnitude distribution and colors, a wavelength-
// dependent PSF, Sersic galaxies (some with spiral arms), diffuse nebulosity
// with dust, sky background, detector noise, hot pixels, and a multi-detector
// mosaic with gaps. Deterministic for a given Config.
//
// Nothing here claims to be what Roman really sees. It exists to exercise the
// pipeline and to demo the app before real data exists.
package synth

import (
	"math"
	"math/rand/v2"
	"runtime"
	"sync"

	"github.com/umarbektokyo/roman/core/color"
	"github.com/umarbektokyo/roman/core/wcs"
)

// Config describes a synthetic observation.
type Config struct {
	Seed       uint64
	Scene      string // "nebula" or "deepfield"
	Cols, Rows int    // detector grid
	DetW, DetH int    // pixels per detector
	Gap        int    // pixels between detectors
	Filters    []string
	RA, Dec    float64 // field center, degrees
	RotDeg     float64
}

// DefaultConfig is the demo dataset size: 3×2 detectors of 1024² (the real
// WFI is 18 detectors of 4088², too heavy for a demo).
func DefaultConfig(scene string, seed uint64) Config {
	return Config{
		Seed: seed, Scene: scene, Cols: 3, Rows: 2, DetW: 1024, DetH: 1024, Gap: 48,
		Filters: []string{"F062", "F087", "F129", "F184"},
		RA:      83.82, Dec: -5.39, RotDeg: 12,
	}
}

// Size is the full mosaic size.
func (c Config) Size() (w, h int) {
	return c.Cols*c.DetW + (c.Cols-1)*c.Gap, c.Rows*c.DetH + (c.Rows-1)*c.Gap
}

// DetectorOrigin is the mosaic pixel of detector d's (0,0); d counts row-major from 0.
func (c Config) DetectorOrigin(d int) (x0, y0 int) {
	return (d % c.Cols) * (c.DetW + c.Gap), (d / c.Cols) * (c.DetH + c.Gap)
}

// WCS of the whole mosaic: TAN at 0.11"/px (Roman WFI's nominal scale).
func (c Config) WCS() wcs.TAN {
	w, h := c.Size()
	s := 0.11 / 3600
	r := c.RotDeg * math.Pi / 180
	return wcs.TAN{
		CRVal: [2]float64{c.RA, c.Dec},
		CRPix: [2]float64{float64(w-1) / 2, float64(h-1) / 2},
		CD:    [2][2]float64{{-s * math.Cos(r), s * math.Sin(r)}, {s * math.Sin(r), s * math.Cos(r)}},
	}
}

// Mosaic is the generated data: one float32 plane per filter (NaN in gaps),
// plus a data-quality plane (bit 2048 = hot pixel, our own convention).
type Mosaic struct {
	W, H    int
	Filters []string
	Planes  [][]float32
	DQ      []uint32
}

const (
	exposure  = 140.0 // seconds
	readNoise = 12.0  // electrons
	DQHot     = 2048
)

type star struct {
	x, y, flux, temp float64
}

type galaxy struct {
	x, y, flux, re, n, q, pa float64
	arms                     float64 // 0 = none
	pitch                    float64
	red                      float64 // 0 blue disk .. 1 red elliptical
}

// Generate builds the mosaic. progress (may be nil) gets fractions in [0,1].
func Generate(c Config, progress func(float64)) *Mosaic {
	if progress == nil {
		progress = func(float64) {}
	}
	W, H := c.Size()
	rng := rand.New(rand.NewPCG(c.Seed, 0x524f4d414e)) // "ROMAN"
	m := &Mosaic{W: W, H: H, Filters: c.Filters, DQ: make([]uint32, W*H)}

	stars := makeStars(rng, c, W, H)
	gals := makeGalaxies(rng, c, W, H)
	neb := makeNebula(c, W, H)
	progress(0.3)

	// detector quirks: small gain offsets, hot pixels shared by all filters
	nd := c.Cols * c.Rows
	gain := make([]float64, nd)
	for d := range gain {
		gain[d] = 1 + 0.015*rng.NormFloat64()
	}
	for d := range nd {
		x0, y0 := c.DetectorOrigin(d)
		for range c.DetW * c.DetH / 2500 {
			x, y := x0+rng.IntN(c.DetW), y0+rng.IntN(c.DetH)
			m.DQ[y*W+x] |= DQHot
		}
	}

	for fi, f := range c.Filters {
		lam, _ := color.Wavelength(f)
		img := make([]float64, W*H)
		// sky: zodiacal-ish, brighter at short wavelengths, slight gradient
		sky := 0.25 + 0.35/lam
		gx, gy := rng.Float64()-0.5, rng.Float64()-0.5
		parallelRows(H, func(y int) {
			for x := range W {
				img[y*W+x] = sky * (1 + 0.08*(gx*float64(x)/float64(W)+gy*float64(y)/float64(H)))
			}
		})
		addNebula(img, neb, lam, c.Scene)
		fwhm := 1.1 + 1.3*lam/2.1 // diffraction-limited-ish: grows with wavelength
		for _, s := range stars {
			addPSF(img, W, H, s.x, s.y, s.flux*planck(lam, s.temp), fwhm)
		}
		for _, g := range gals {
			addGalaxy(img, W, H, g, lam)
		}
		// noise, detector gain, hot pixels, gaps
		plane := make([]float32, W*H)
		seed := c.Seed*7919 + uint64(fi)*104729
		parallelRows(H, func(y int) {
			for x := range W {
				i := y*W + x
				d, inside := c.detectorAt(x, y)
				if !inside {
					plane[i] = float32(math.NaN())
					continue
				}
				s := img[i] * gain[d]
				electrons := s * exposure
				sigma := math.Sqrt(math.Max(electrons, 0)+readNoise*readNoise) / exposure
				v := s + sigma*gauss(seed, uint64(i))
				if m.DQ[i]&DQHot != 0 {
					v += 40 + 400*hash01(seed^0xbeef, uint64(i))
				}
				plane[i] = float32(v)
			}
		})
		m.Planes = append(m.Planes, plane)
		progress(0.3 + 0.7*float64(fi+1)/float64(len(c.Filters)))
	}
	return m
}

func (c Config) detectorAt(x, y int) (int, bool) {
	cx, ox := x/(c.DetW+c.Gap), x%(c.DetW+c.Gap)
	cy, oy := y/(c.DetH+c.Gap), y%(c.DetH+c.Gap)
	if ox >= c.DetW || oy >= c.DetH || cx >= c.Cols || cy >= c.Rows {
		return 0, false
	}
	return cy*c.Cols + cx, true
}

func makeStars(rng *rand.Rand, c Config, W, H int) []star {
	area := float64(W*H) / 1e6
	n := int(900 * area)
	if c.Scene == "deepfield" {
		n = int(350 * area)
	}
	var out []star
	// dN/dm ∝ 10^(0.3 m) between m0 and m1: inverse-CDF sampling
	m0, m1 := 15.0, 27.5
	a, b := math.Pow(10, 0.3*m0), math.Pow(10, 0.3*m1)
	for range n {
		mag := math.Log10(a+(b-a)*rng.Float64()) / 0.3
		temp := 2800 + 9000*math.Pow(rng.Float64(), 2.2) // mostly cool stars
		if rng.Float64() < 0.04 {
			temp = 12000 + 18000*rng.Float64()
		}
		out = append(out, star{rng.Float64() * float64(W), rng.Float64() * float64(H), magFlux(mag), temp})
	}
	if c.Scene == "nebula" { // a young, blue cluster near the nebula's heart
		cx, cy := clusterX*float64(W), clusterY*float64(H)
		for range 260 {
			r := 70 * math.Abs(rng.NormFloat64())
			t := rng.Float64() * 2 * math.Pi
			mag := 16.5 + 6*math.Pow(rng.Float64(), 0.6)
			out = append(out, star{cx + r*math.Cos(t), cy + r*math.Sin(t), magFlux(mag), 9000 + 25000*rng.Float64()})
		}
	}
	return out
}

// magFlux: AB-ish magnitude to e/s with a made-up zero point (26.5).
func magFlux(m float64) float64 { return math.Pow(10, -0.4*(m-26.5)) }

// planck returns blackbody flux at lam (µm) for temp (K), normalized to 1 at 1.3 µm,
// in photon-ish units so cool stars come out red, hot ones blue.
func planck(lam, temp float64) float64 {
	bb := func(l float64) float64 { return 1 / (l * l * l * l * (math.Exp(14388/(l*temp)) - 1)) }
	return bb(lam) / bb(1.3)
}

func addPSF(img []float64, W, H int, x, y, flux, fwhm float64) {
	// Moffat beta=2.5 core + faint wide halo (scattered light)
	const beta = 2.5
	alpha := fwhm / (2 * math.Sqrt(math.Pow(2, 1/beta)-1))
	norm := (beta - 1) / (math.Pi * alpha * alpha)
	halo := 0.02
	hs := 6 * fwhm
	hnorm := 1 / (2 * math.Pi * hs * hs)
	r := 3*fwhm + 4*fwhm*math.Max(0, math.Log10(flux))
	r = math.Min(r, 160)
	x0, x1 := int(math.Max(0, x-r)), int(math.Min(float64(W-1), x+r))
	y0, y1 := int(math.Max(0, y-r)), int(math.Min(float64(H-1), y+r))
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			dx, dy := float64(px)+0.5-x, float64(py)+0.5-y
			r2 := dx*dx + dy*dy
			v := (1-halo)*norm*math.Pow(1+r2/(alpha*alpha), -beta) + halo*hnorm*math.Exp(-r2/(2*hs*hs))
			img[py*W+px] += flux * v
		}
	}
}

func makeGalaxies(rng *rand.Rand, c Config, W, H int) []galaxy {
	n := 25
	if c.Scene == "deepfield" {
		n = 140
	}
	var out []galaxy
	for i := range n {
		g := galaxy{
			x: rng.Float64() * float64(W), y: rng.Float64() * float64(H),
			re: 2.5 + 10*math.Pow(rng.Float64(), 3), q: 0.3 + 0.7*rng.Float64(), pa: rng.Float64() * math.Pi,
			red: rng.Float64(),
		}
		g.n = 0.8 + 3.2*g.red
		g.flux = magFlux(19+6*rng.Float64()) * (g.re / 4)
		if c.Scene == "deepfield" && i < 3 { // a few big showpieces
			g.re = 55 + 45*rng.Float64()
			g.flux = magFlux(12.8 + rng.Float64())
			g.q = 0.55 + 0.4*rng.Float64()
			g.red = 0.15 * rng.Float64()
			g.n = 0.7
			g.arms = 0.9
			g.pitch = 0.2 + 0.08*rng.Float64()
		}
		out = append(out, g)
	}
	return out
}

func addGalaxy(img []float64, W, H int, g galaxy, lam float64) {
	bn := 2*g.n - 1.0/3 + 4/(405*g.n)
	// color: red galaxies brighter at long wavelengths, disks bluer
	col := math.Pow(lam/1.3, 0.8*g.red-0.5)
	norm := g.flux * col / (2 * math.Pi * g.re * g.re * g.q * 3) // rough
	r := 7 * g.re
	ca, sa := math.Cos(g.pa), math.Sin(g.pa)
	x0, x1 := int(math.Max(0, g.x-r)), int(math.Min(float64(W-1), g.x+r))
	y0, y1 := int(math.Max(0, g.y-r)), int(math.Min(float64(H-1), g.y+r))
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			dx, dy := float64(px)+0.5-g.x, float64(py)+0.5-g.y
			u := dx*ca + dy*sa
			v := (-dx*sa + dy*ca) / g.q
			rr := math.Hypot(u, v)
			val := math.Exp(-bn * (math.Pow(rr/g.re, 1/g.n) - 1))
			if g.arms > 0 {
				th := math.Atan2(v, u)
				rn := math.Max(rr/g.re, 0.25)
				phase := 2*th - math.Log(rn)/math.Tan(g.pitch)
				arm := math.Pow(0.5+0.5*math.Cos(phase), 4)
				// clumpy star-forming knots along the arms
				knots := 0.55 + 0.9*valueNoise(uint64(g.x*7+g.y), u/6, v/6)
				fade := smooth01(rr / (0.35 * g.re)) // arms start outside the bulge
				// arms are bluer (young stars): stronger at short wavelengths
				val *= 0.45 + fade*g.arms*1.8*arm*knots*math.Pow(1.3/lam, 1.1)
				// dust lane on the inner edge of each arm absorbs blue light
				lane := math.Pow(0.5+0.5*math.Cos(phase+0.9), 12) * fade
				val *= 1 - 0.55*lane*math.Pow(1.3/lam, 0.7)
				// red-yellow bulge
				bs := 0.12 * g.re
				val += 4 * math.Exp(-rr*rr/(2*bs*bs)) * math.Pow(lam/1.3, 0.7)
			}
			img[py*W+px] += norm * val
		}
	}
}

// nebula holds scalar fields shared by all filters.
type nebula struct {
	gas, dust, ion []float32 // ion: how close to the hot cluster (0..1)
}

// where the young cluster (and the nebula's heart) sits, as a fraction of the mosaic
const clusterX, clusterY = 0.63, 0.30

func makeNebula(c Config, W, H int) nebula {
	n := nebula{gas: make([]float32, W*H), dust: make([]float32, W*H), ion: make([]float32, W*H)}
	strength := 1.0
	if c.Scene == "deepfield" {
		strength = 0.15 // faint galactic cirrus only
	}
	s := c.Seed
	cx, cy := clusterX*float64(W), clusterY*float64(H)
	diag := math.Hypot(float64(W), float64(H))
	parallelRows(H, func(y int) {
		for x := range W {
			fx, fy := float64(x)/700, float64(y)/700
			// domain warp for wispy filaments
			wx := fbm(s+11, fx*1.3, fy*1.3, 4)
			wy := fbm(s+23, fx*1.3+5.2, fy*1.3+1.3, 4)
			g := fbm(s+37, fx+1.8*wx, fy+1.8*wy, 7)
			g = math.Max(0, g-0.42) * 2.4
			g = g * g
			// concentrate toward the cluster
			d := math.Hypot(float64(x)-cx, float64(y)-cy) / diag
			g *= strength * (0.25 + 1.6*math.Exp(-d*d*9))
			dust := fbm(s+51, fx*2+wx, fy*2-wy, 6)
			dust = math.Max(0, dust-0.5) * 3
			n.gas[y*W+x] = float32(g)
			n.ion[y*W+x] = float32(math.Exp(-d * d * 30))
			n.dust[y*W+x] = float32(dust * strength)
		}
	})
	return n
}

func addNebula(img []float64, n nebula, lam float64, scene string) {
	// Hα (0.656 µm) sits in F062: ionized gas glows most in the bluest filter.
	// Warm dust emits and scatters more at long wavelengths. Dust absorbs
	// more at short wavelengths (extinction ∝ 1/λ).
	// Near the cluster the gas is ionized and glows at short wavelengths;
	// farther out it's cooler and redder. Pure fiction tuned to look plausible.
	short := math.Exp(-math.Pow((lam-0.62)/0.3, 2))
	long := math.Pow(lam/2.1, 2)
	ext := 1.4 / lam
	amp := 3.0
	if scene == "deepfield" {
		amp, short = 1.2, 0.3+0.7*short
	}
	for i := range img {
		g, d, io := float64(n.gas[i]), float64(n.dust[i]), float64(n.ion[i])
		img[i] += amp * (g*io*(2.6*short+0.25) + g*(1-io)*(0.25+1.1*long) + 0.5*d*g*long)
		img[i] *= math.Exp(-ext * d * 0.8)
	}
}

func smooth01(t float64) float64 {
	t = math.Min(math.Max(t, 0), 1)
	return t * t * (3 - 2*t)
}

// --- deterministic, order-independent noise -------------------------------

func hash(seed, i uint64) uint64 {
	z := seed + i*0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func hash01(seed, i uint64) float64 { return float64(hash(seed, i)>>11) / (1 << 53) }

func gauss(seed, i uint64) float64 {
	u1 := hash01(seed, 2*i) + 1e-300
	u2 := hash01(seed, 2*i+1)
	return math.Sqrt(-2*math.Log(u1)) * math.Cos(2*math.Pi*u2)
}

func lattice(seed uint64, x, y int64) float64 {
	return hash01(seed, uint64(x)*73856093^uint64(y)*19349663)
}

func valueNoise(seed uint64, x, y float64) float64 {
	x0, y0 := math.Floor(x), math.Floor(y)
	tx, ty := x-x0, y-y0
	tx, ty = tx*tx*(3-2*tx), ty*ty*(3-2*ty)
	ix, iy := int64(x0), int64(y0)
	a := lattice(seed, ix, iy)
	b := lattice(seed, ix+1, iy)
	c := lattice(seed, ix, iy+1)
	d := lattice(seed, ix+1, iy+1)
	return a + (b-a)*tx + (c-a)*ty + (a-b-c+d)*tx*ty
}

func fbm(seed uint64, x, y float64, oct int) float64 {
	sum, amp, norm := 0.0, 0.5, 0.0
	for o := range oct {
		sum += amp * valueNoise(seed+uint64(o)*131, x, y)
		norm += amp
		x, y = x*2.03+17.1, y*2.03-9.7
		amp *= 0.55
	}
	return sum / norm
}

func parallelRows(h int, fn func(y int)) {
	var wg sync.WaitGroup
	rows := make(chan int, h)
	for y := range h {
		rows <- y
	}
	close(rows)
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for y := range rows {
				fn(y)
			}
		})
	}
	wg.Wait()
}
