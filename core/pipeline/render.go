package pipeline

import (
	"encoding/json"
	"math"

	"github.com/umarbektokyo/roman/core/color"
)

// ChannelParams are the per-filter knobs. Black and White are in raw units
// (after background removal).
type ChannelParams struct {
	Filter string  `json:"f"`
	Black  float64 `json:"b"`
	White  float64 `json:"w"`
	Hue    float64 `json:"h"` // degrees; <0 = white
	On     bool    `json:"on"`
}

// Params is the whole recipe. It is what goes into the share URL.
type Params struct {
	Channels   []ChannelParams `json:"ch"`
	Mood       string          `json:"mood"`
	Stretch    string          `json:"st"`   // asinh | log | sqrt | linear
	Soft       float64         `json:"soft"` // asinh softening β / log strength, normalized units
	Preserve   bool            `json:"pc"`   // color-preserving stretch (Lupton et al. 2004)
	Exposure   float64         `json:"ex"`   // stops, applied before stretch
	Highlights float64         `json:"hl"`   // 0..1 star/highlight softening
	Saturation float64         `json:"sat"`  // 1 = unchanged
	Denoise    float64         `json:"dn"`   // 0..1
	Shadows    float64         `json:"sh"`   // -1..1: lift (+) or sink (-) faint light after the stretch
	Vignette   float64         `json:"vig"`  // 0..1: darken toward the frame's corners
	Stars      float64         `json:"sr"`   // 0..1: blend toward the starless layer (1 = stars removed)
	Sharpen    float64         `json:"shp"`  // 0..1: unsharp mask on the 3×3 mean, only where there is signal
	Warmth     float64         `json:"tmp"`  // -1..1: cooler / warmer, applied before the stretch
	Sky        float64         `json:"sky"`  // -1..1: + darkens the sky (moves black up), - lifts it
	// Crop is the output frame in full-res image px (x, y, w, h). nil = whole image.
	// The vignette is centered on it.
	Crop   *[4]float64 `json:"crop,omitempty"`
	Stages Stages      `json:"stg"`
}

// Frame returns the output rectangle in whole pixels, clamped to the image.
func (p Params) Frame(W, H int) (x0, y0, w, h int) {
	if p.Crop == nil {
		return 0, 0, W, H
	}
	c := *p.Crop
	x0 = min(max(int(math.Round(c[0])), 0), W-1)
	y0 = min(max(int(math.Round(c[1])), 0), H-1)
	x1 := min(max(int(math.Round(c[0]+c[2])), x0+1), W)
	y1 := min(max(int(math.Round(c[1]+c[3])), y0+1), H)
	return x0, y0, x1 - x0, y1 - y0
}

// Stages switches pipeline steps on and off (geek mode). A stage missing
// from JSON is on, so recipes made before a stage existed keep working.
type Stages struct {
	Background bool `json:"bg"` // subtract fitted sky plane (off = add it back)
	Denoise    bool `json:"dn"`
	Stretch    bool `json:"st"`
	Highlights bool `json:"hl"`
	Color      bool `json:"co"` // off = mono
	Saturation bool `json:"sa"`
	Shadows    bool `json:"sh"`
	Vignette   bool `json:"vg"`
	Stars      bool `json:"sr"`
	Sharpen    bool `json:"sp"`
	Warmth     bool `json:"wm"`
}

// UnmarshalJSON starts from every stage on.
func (s *Stages) UnmarshalJSON(b []byte) error {
	type plain Stages
	v := plain(AllStages)
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*s = Stages(v)
	return nil
}

// AllStages is every stage on.
var AllStages = Stages{true, true, true, true, true, true, true, true, true, true, true}

// SkyTarget is where auto puts the sky after stretch: dark but not black,
// so faint structure stays visible.
const SkyTarget = 0.09

// Auto picks defaults that look good with no knobs touched:
// black a bit under the sky, white near the brightest 0.05%, and the asinh
// softening solved so the sky lands at SkyTarget.
func Auto(p *Prepared) Params {
	fr := p.Frame
	filters := make([]string, len(fr.Channels))
	for i, c := range fr.Channels {
		filters[i] = c.Filter
	}
	mood := color.Moods[0]
	hues := color.Hues(filters, mood)
	par := Params{Mood: mood.ID, Stretch: "asinh", Preserve: true, Saturation: mood.Sat,
		Highlights: 0.35, Denoise: 0.25, Stages: AllStages}
	if fr.Prestretched {
		par.Stretch, par.Soft, par.Preserve, par.Saturation, par.Highlights, par.Denoise = "linear", 0, false, 1, 0, 0
		par.Mood = "source"
		for i, f := range filters {
			h := -1.0
			switch f {
			case "R":
				h = 0
			case "G":
				h = 120
			case "B":
				h = 240
			}
			par.Channels = append(par.Channels, ChannelParams{Filter: f, Black: 0, White: 1, Hue: h, On: true})
			_ = i
		}
		return par
	}
	// Sky level in normalized units: about 1.5σ above black, averaged over
	// channels. Then every channel's black is set so its sky sits at exactly
	// that level, which makes the empty sky neutral grey instead of tinted.
	sky := 0.0
	for _, st := range p.Stats {
		white := st.PctValue(99.95)
		black := st.Median - 1.5*st.Sigma
		sky += (st.Median - black) / math.Max(white-black, 1e-12)
	}
	sky /= math.Max(1, float64(len(p.Stats)))
	sky = math.Min(sky, 0.05)
	for i, st := range p.Stats {
		white := st.PctValue(99.95)
		black := (st.Median - sky*white) / (1 - sky)
		if white <= black {
			white = black + 1
		}
		par.Channels = append(par.Channels, ChannelParams{Filter: filters[i], Black: black, White: white, Hue: hues[i], On: true})
	}
	par.Soft = SolveSoft(sky, SkyTarget)
	return par
}

// SolveSoft finds β with asinh(x/β)/asinh(1/β) = target (bisection on log β).
func SolveSoft(x, target float64) float64 {
	if x <= 0 || x >= target {
		return 1
	}
	lo, hi := math.Log(1e-6), math.Log(10.0)
	for range 80 {
		mid := (lo + hi) / 2
		if asinhStretch(x, math.Exp(mid)) > target {
			lo = mid // too bright: more softening
		} else {
			hi = mid
		}
	}
	return math.Exp((lo + hi) / 2)
}

func asinhStretch(x, b float64) float64 { return math.Asinh(x/b) / math.Asinh(1/b) }

// StretchFn maps normalized x (0 = black, 1 = white) to display brightness.
func StretchFn(kind string, x, soft float64) float64 {
	switch kind {
	case "asinh":
		return asinhStretch(x, math.Max(soft, 1e-6))
	case "log":
		a := 1 / math.Max(soft, 1e-6)
		return math.Log1p(a*math.Max(x, 0)) / math.Log1p(a)
	case "sqrt":
		return math.Sqrt(math.Max(x, 0))
	default:
		return x
	}
}

// Image is display RGB in [0,1], row-major, 3 floats per pixel.
type Image struct {
	W, H int
	Pix  []float32
}

// Render runs the per-pixel stages over a prepared frame at full resolution.
// It mirrors the fragment shader in web/gl.js, stage for stage.
func Render(p *Prepared, par Params) *Image {
	fx, fy, fw, fh := par.Frame(p.Frame.W, p.Frame.H)
	return RenderRect(p, par, fx, fy, fw, fh, [4]int{fx, fy, fw, fh})
}

// RenderRect renders the rectangle (fx, fy, fw, fh) of the frame (inside it)
// with the vignette centred on vf (x, y, w, h in the same pixels, which may
// reach beyond the frame): one piece of a bigger picture, as the browser's
// full-resolution export renders it cell by cell.
func RenderRect(p *Prepared, par Params, fx, fy, fw, fh int, vf [4]int) *Image {
	fr := p.Frame
	W, H := fr.W, fr.H
	n := len(fr.Channels)
	out := &Image{W: fw, H: fh, Pix: make([]float32, 3*fw*fh)}
	vig := vignetter(par, vf[0], vf[1], vf[2], vf[3])
	hues := make([]float64, n)
	on := make([]bool, n)
	for i := range n {
		if i < len(par.Channels) {
			hues[i], on[i] = par.Channels[i].Hue, par.Channels[i].On
		}
		if !par.Stages.Color {
			hues[i] = -1
		}
	}
	wts := color.Weights(hues, on)
	expo := math.Exp2(par.Exposure)
	var starless [][]float32
	if par.Stages.Stars && par.Stars > 0 {
		starless = p.Starless()
	}
	skyK := skyShift(par)
	parallelRows(fh, func(oy int) {
		v := make([]float64, n)
		y := fy + oy
		for ox := range fw {
			x := fx + ox
			i := y*W + x
			o := oy*fw + ox
			gap := false
			for c := range n {
				cp := par.Channels[c]
				raw := float64(fr.Channels[c].Pix[i])
				if raw != raw {
					gap = true
					break
				}
				dn, sp := par.Stages.Denoise && par.Denoise > 0, par.Stages.Sharpen && par.Sharpen > 0
				if dn || sp {
					raw = detailPx(fr.Channels[c].Pix, W, H, x, y, raw, par, dn, sp, cp, p.Stats[c].Sigma)
				}
				if starless != nil {
					s := float64(starless[c][i])
					raw = s + (1-par.Stars)*(raw-s)
				}
				if !par.Stages.Background {
					b := p.Stats[c].Background
					raw += b[0] + b[1]*float64(x) + b[2]*float64(y)
				}
				v[c] = ((raw-cp.Black)/(cp.White-cp.Black)*expo - skyK) / (1 - skyK)
			}
			if gap {
				continue // stays black
			}
			r, g, b := composeStretch(v, wts, par)
			f := vig(float64(x)+0.5, float64(y)+0.5)
			out.Pix[3*o], out.Pix[3*o+1], out.Pix[3*o+2] = float32(r*f), float32(g*f), float32(b*f)
		}
	})
	return out
}

// vignetter returns the brightness factor at image point (x, y): 1 in the
// middle of the frame, 1-Vignette in its corners.
func vignetter(par Params, fx, fy, fw, fh int) func(x, y float64) float64 {
	if par.Vignette <= 0 || !par.Stages.Vignette {
		return func(float64, float64) float64 { return 1 }
	}
	cx, cy := float64(fx)+float64(fw)/2, float64(fy)+float64(fh)/2
	hx, hy := float64(fw)/2, float64(fh)/2
	return func(x, y float64) float64 {
		d := math.Hypot((x-cx)/hx, (y-cy)/hy) / math.Sqrt2
		return 1 - par.Vignette*smoothstep(0.25, 1, d)
	}
}

// skyShift is how far the black point moves, in normalized units.
func skyShift(par Params) float64 { return 0.03 * par.Sky }

// detailPx uses the 3×3 mean twice: it smooths toward it where the pixel is
// near the noise floor (denoise), and pushes away from it where there is
// real signal (sharpen), so sharpening never amplifies the noise.
func detailPx(pix []float32, W, H, x, y int, raw float64, par Params, dn, sp bool, cp ChannelParams, sigma float64) float64 {
	sum, cnt := 0.0, 0.0
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			xx, yy := min(max(x+dx, 0), W-1), min(max(y+dy, 0), H-1)
			v := float64(pix[yy*W+xx])
			if v == v {
				sum += v
				cnt++
			}
		}
	}
	mean := sum / cnt
	// signal-to-noise of the smoothed value decides how much to smooth
	snr := (mean - cp.Black) / (math.Max(sigma, 1e-12) * 6)
	sig := smoothstep(0.3, 1.5, snr)
	out := raw
	if dn {
		out += (mean - raw) * par.Denoise * (1 - sig)
	}
	if sp {
		out += (raw - mean) * par.Sharpen * 1.5 * sig
	}
	return out
}

func smoothstep(a, b, x float64) float64 {
	t := math.Min(math.Max((x-a)/(b-a), 0), 1)
	return t * t * (3 - 2*t)
}

// composeStretch: channels → RGB, stretch, highlight roll-off, saturation.
func composeStretch(v []float64, wts [][3]float64, par Params) (r, g, b float64) {
	var rgb [3]float64
	for c := range v {
		for k := range 3 {
			rgb[k] += wts[c][k] * v[c]
		}
	}
	// warmth: a white-balance tilt before the stretch (r up, b down, or back)
	if par.Stages.Warmth && par.Warmth != 0 {
		rgb[0] *= 1 + 0.3*par.Warmth
		rgb[2] *= 1 - 0.3*par.Warmth
	}
	if par.Stages.Stretch {
		if par.Preserve {
			I := (rgb[0] + rgb[1] + rgb[2]) / 3
			if I > 1e-9 {
				f := StretchFn(par.Stretch, I, par.Soft) / I
				for k := range 3 {
					rgb[k] *= f
				}
			} else {
				rgb = [3]float64{}
			}
		} else {
			for k := range 3 {
				rgb[k] = StretchFn(par.Stretch, rgb[k], par.Soft)
			}
		}
	}
	for k := range 3 {
		rgb[k] = math.Max(rgb[k], 0)
	}
	// saturation around luminance (Rec. 709 weights)
	if par.Stages.Saturation {
		L := 0.2126*rgb[0] + 0.7152*rgb[1] + 0.0722*rgb[2]
		for k := range 3 {
			rgb[k] = math.Max(L+par.Saturation*(rgb[k]-L), 0)
		}
	}
	// shadows: bend the low end of the tone curve, black and white stay put
	if par.Stages.Shadows && par.Shadows != 0 {
		for k := range 3 {
			y := math.Min(rgb[k], 1)
			rgb[k] += par.Shadows * 0.9 * y * (1 - y) * (1 - y)
		}
	}
	// highlights: soft knee on the brightest component, hue kept by scaling
	m := math.Max(rgb[0], math.Max(rgb[1], rgb[2]))
	if par.Stages.Highlights && par.Highlights > 0 {
		knee := 1 - 0.7*par.Highlights
		if m > knee {
			mm := knee + (1-knee)*math.Tanh((m-knee)/(1-knee))
			for k := range 3 {
				rgb[k] *= mm / m
			}
			m = mm
		}
	}
	if m > 1 { // never clip one channel alone: that shifts hue
		for k := range 3 {
			rgb[k] /= m
		}
	}
	return rgb[0], rgb[1], rgb[2]
}
