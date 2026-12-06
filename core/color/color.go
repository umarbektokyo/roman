// Package color maps telescope filters to display colors.
//
// Roman's WFI sees near-infrared light our eyes can't see. A "true color"
// image doesn't exist; the convention (used for Hubble and JWST too) is
// chromatic ordering: shortest wavelength = blue, longest = red.
package color

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// wavelengths in micrometres (center), imaging filters of Roman's WFI.
var wavelengths = map[string]float64{
	"F062": 0.620, "F087": 0.869, "F106": 1.060, "F129": 1.293,
	"F146": 1.464, "F158": 1.577, "F184": 1.842, "F213": 2.125,
	// plain RGB channels from press images, as rough visual wavelengths
	"R": 0.65, "G": 0.53, "B": 0.45,
}

// Wavelength returns the center wavelength in µm. Unknown "Fnnn" names fall
// back to nnn/100 µm (the WFI naming rule); ok is false if nothing fits.
func Wavelength(filter string) (um float64, ok bool) {
	f := strings.ToUpper(strings.TrimSpace(filter))
	if w, ok := wavelengths[f]; ok {
		return w, true
	}
	if len(f) >= 4 && f[0] == 'F' {
		if n, err := strconv.Atoi(f[1:4]); err == nil {
			return float64(n) / 100, true
		}
	}
	return 0, false
}

// Order returns channel indices sorted from shortest to longest wavelength.
func Order(filters []string) []int {
	idx := make([]int, len(filters))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		wa, _ := Wavelength(filters[idx[a]])
		wb, _ := Wavelength(filters[idx[b]])
		return wa < wb
	})
	return idx
}

// Mood is a named way of giving each filter a hue.
type Mood struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Desc  string  `json:"desc"`
	Short float64 `json:"short"` // hue in degrees for the shortest wavelength
	Long  float64 `json:"long"`  // hue for the longest
	Sat   float64 `json:"sat"`   // default saturation multiplier
}

// Moods are the presets shown in guided mode. The first is the default.
var Moods = []Mood{
	{"natural", "Natural", "Shortest wavelength blue, longest red: the usual convention.", 235, 0, 1.15},
	{"vivid", "Vivid", "Same order, pushed further apart and more saturated.", 250, -15, 1.6},
	{"ice", "Ice", "Cool blues and teals, warm only in the reddest filter.", 225, 30, 0.9},
	{"ember", "Ember", "Warm: golds and reds, blue only in the shortest filter.", 200, -10, 1.1},
	{"mono", "Mono", "All filters added up as brightness. No color.", 235, 0, 0},
}

// MoodByID returns the mood or the default.
func MoodByID(id string) Mood {
	for _, m := range Moods {
		if m.ID == id {
			return m
		}
	}
	return Moods[0]
}

// Hues assigns each channel a hue: evenly spaced from m.Short (bluest filter)
// to m.Long (reddest), in wavelength order. One channel gets hue -1 (white).
func Hues(filters []string, m Mood) []float64 {
	h := make([]float64, len(filters))
	if len(filters) == 1 {
		h[0] = -1
		return h
	}
	short, long := m.Short, m.Long
	if len(filters) == 2 { // two filters: keep some green so the result isn't magenta
		short, long = short-25, long+30
	}
	for rank, i := range Order(filters) {
		t := float64(rank) / float64(len(filters)-1)
		h[i] = math.Mod(short+(long-short)*t+360, 360)
	}
	return h
}

// HueRGB is a fully saturated color for hue in degrees; hue < 0 is white.
// It matches hueRGB() in web/gl.js.
func HueRGB(h float64) [3]float64 {
	if h < 0 {
		return [3]float64{1, 1, 1}
	}
	h = math.Mod(h, 360) / 60
	f := func(n float64) float64 {
		k := math.Mod(n+h, 6)
		return 1 - math.Max(0, math.Min(math.Min(k, 4-k), 1))
	}
	return [3]float64{f(5), f(3), f(1)}
}

// Weights turns hues into a 3×N mixing matrix (row per channel: r,g,b) so
// that equal signal in every enabled channel comes out neutral white with
// brightness 1. Disabled channels get zero weight.
func Weights(hues []float64, enabled []bool) [][3]float64 {
	w := make([][3]float64, len(hues))
	var sum [3]float64
	for i, h := range hues {
		if enabled != nil && !enabled[i] {
			continue
		}
		w[i] = HueRGB(h)
		for k := range 3 {
			sum[k] += w[i][k]
		}
	}
	for i := range w {
		for k := range 3 {
			if sum[k] > 0 {
				w[i][k] /= sum[k]
			}
		}
	}
	return w
}
