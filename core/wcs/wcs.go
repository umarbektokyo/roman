// Package wcs is just enough world-coordinate math for RA/Dec readout:
// zenithal projections (gnomonic TAN, stereographic STG) with a linear CD
// matrix, as in FITS WCS paper II (Calabretta & Greisen 2002), LONPOLE 180.
package wcs

import (
	"fmt"
	"math"
)

// TAN maps 0-based pixel (x, y) to sky (RA, Dec) in degrees.
// CRPix is 0-based here (FITS CRPIX minus 1). Despite the name it also does
// STG when Proj says so; the zero value is TAN.
type TAN struct {
	CRVal [2]float64    `json:"crval"`          // RA, Dec of the reference point, degrees
	CRPix [2]float64    `json:"crpix"`          // reference pixel, 0-based
	CD    [2][2]float64 `json:"cd"`             // degrees per pixel
	Proj  string        `json:"proj,omitempty"` // "" or "TAN", or "STG"
}

const d2r = math.Pi / 180

// PixToWorld returns RA in [0,360) and Dec in degrees.
func (w *TAN) PixToWorld(x, y float64) (ra, dec float64) {
	if w.Proj == "STG" {
		return w.stgToWorld(x, y)
	}
	dx, dy := x-w.CRPix[0], y-w.CRPix[1]
	// intermediate world coords in radians
	xi := (w.CD[0][0]*dx + w.CD[0][1]*dy) * d2r
	eta := (w.CD[1][0]*dx + w.CD[1][1]*dy) * d2r
	a0, d0 := w.CRVal[0]*d2r, w.CRVal[1]*d2r
	den := math.Cos(d0) - eta*math.Sin(d0)
	a := a0 + math.Atan2(xi, den)
	d := math.Atan2(math.Sin(d0)+eta*math.Cos(d0), math.Hypot(xi, den))
	ra = math.Mod(a/d2r+360, 360)
	return ra, d / d2r
}

// WorldToPix is the inverse of PixToWorld. ok is false behind the tangent plane.
func (w *TAN) WorldToPix(ra, dec float64) (x, y float64, ok bool) {
	if w.Proj == "STG" {
		return w.stgToPix(ra, dec)
	}
	a, d := ra*d2r, dec*d2r
	a0, d0 := w.CRVal[0]*d2r, w.CRVal[1]*d2r
	cosc := math.Sin(d0)*math.Sin(d) + math.Cos(d0)*math.Cos(d)*math.Cos(a-a0)
	if cosc <= 0 {
		return 0, 0, false
	}
	xi := math.Cos(d) * math.Sin(a-a0) / cosc / d2r
	eta := (math.Cos(d0)*math.Sin(d) - math.Sin(d0)*math.Cos(d)*math.Cos(a-a0)) / cosc / d2r
	det := w.CD[0][0]*w.CD[1][1] - w.CD[0][1]*w.CD[1][0]
	dx := (w.CD[1][1]*xi - w.CD[0][1]*eta) / det
	dy := (-w.CD[1][0]*xi + w.CD[0][0]*eta) / det
	return dx + w.CRPix[0], dy + w.CRPix[1], true
}

// stgToWorld: intermediate coords → native (φ, θ) → celestial, with φp = 180°.
func (w *TAN) stgToWorld(px, py float64) (ra, dec float64) {
	dx, dy := px-w.CRPix[0], py-w.CRPix[1]
	x := w.CD[0][0]*dx + w.CD[0][1]*dy // degrees
	y := w.CD[1][0]*dx + w.CD[1][1]*dy
	r := math.Hypot(x, y)
	phi := math.Atan2(x, -y)
	theta := math.Pi/2 - 2*math.Atan(r*d2r/2) // STG: R = (360/π) tan((90°−θ)/2)
	a0, d0 := w.CRVal[0]*d2r, w.CRVal[1]*d2r
	dphi := phi - math.Pi
	sd := math.Sin(theta)*math.Sin(d0) + math.Cos(theta)*math.Cos(d0)*math.Cos(dphi)
	a := a0 + math.Atan2(-math.Cos(theta)*math.Sin(dphi), math.Sin(theta)*math.Cos(d0)-math.Cos(theta)*math.Sin(d0)*math.Cos(dphi))
	return math.Mod(a/d2r+720, 360), math.Asin(math.Max(-1, math.Min(1, sd))) / d2r
}

func (w *TAN) stgToPix(ra, dec float64) (px, py float64, ok bool) {
	a, d := ra*d2r, dec*d2r
	a0, d0 := w.CRVal[0]*d2r, w.CRVal[1]*d2r
	st := math.Sin(d)*math.Sin(d0) + math.Cos(d)*math.Cos(d0)*math.Cos(a-a0)
	theta := math.Asin(math.Max(-1, math.Min(1, st)))
	if theta <= -math.Pi/2+1e-12 {
		return 0, 0, false // the antipode maps to infinity
	}
	phi := math.Pi + math.Atan2(-math.Cos(d)*math.Sin(a-a0), math.Sin(d)*math.Cos(d0)-math.Cos(d)*math.Sin(d0)*math.Cos(a-a0))
	r := 2 * math.Tan((math.Pi/2-theta)/2) / d2r
	x, y := r*math.Sin(phi), -r*math.Cos(phi)
	det := w.CD[0][0]*w.CD[1][1] - w.CD[0][1]*w.CD[1][0]
	dx := (w.CD[1][1]*x - w.CD[0][1]*y) / det
	dy := (-w.CD[1][0]*x + w.CD[0][0]*y) / det
	return dx + w.CRPix[0], dy + w.CRPix[1], true
}

// Shift returns a copy whose pixel origin is moved by (ox, oy):
// pixel (x, y) in the result is pixel (x+ox, y+oy) in w.
func (w TAN) Shift(ox, oy float64) TAN {
	w.CRPix[0] -= ox
	w.CRPix[1] -= oy
	return w
}

// Scale returns a copy for an image binned by factor f (f=2 halves the size).
func (w TAN) Scale(f float64) TAN {
	w.CRPix[0] = (w.CRPix[0]+0.5)/f - 0.5
	w.CRPix[1] = (w.CRPix[1]+0.5)/f - 0.5
	for i := range 2 {
		for j := range 2 {
			w.CD[i][j] *= f
		}
	}
	return w
}

// PixelScaleArcsec is the mean pixel size in arcseconds.
func (w *TAN) PixelScaleArcsec() float64 {
	det := math.Abs(w.CD[0][0]*w.CD[1][1] - w.CD[0][1]*w.CD[1][0])
	return math.Sqrt(det) * 3600
}

// FormatRA gives "hh:mm:ss.ss".
func FormatRA(ra float64) string {
	h := ra / 15
	hh := math.Floor(h)
	m := (h - hh) * 60
	mm := math.Floor(m)
	s := (m - mm) * 60
	if s >= 59.995 {
		s, mm = 0, mm+1
	}
	if mm >= 60 {
		mm, hh = 0, hh+1
	}
	return fmt.Sprintf("%02.0f:%02.0f:%05.2f", math.Mod(hh, 24), mm, s)
}

// FormatDec gives "+dd:mm:ss.s".
func FormatDec(dec float64) string {
	sign := "+"
	if dec < 0 {
		sign, dec = "-", -dec
	}
	dd := math.Floor(dec)
	m := (dec - dd) * 60
	mm := math.Floor(m)
	s := (m - mm) * 60
	if s >= 59.95 {
		s, mm = 0, mm+1
	}
	if mm >= 60 {
		mm, dd = 0, dd+1
	}
	return fmt.Sprintf("%s%02.0f:%02.0f:%04.1f", sign, dd, mm, s)
}

// FITSCards returns standard FITS WCS keywords (1-based CRPIX).
func (w *TAN) FITSCards() map[string]string {
	f := func(v float64) string { return fmt.Sprintf("%.10g", v) }
	p := "TAN"
	if w.Proj == "STG" {
		p = "STG"
	}
	return map[string]string{
		"CTYPE1": "RA---" + p, "CTYPE2": "DEC--" + p,
		"CRVAL1": f(w.CRVal[0]), "CRVAL2": f(w.CRVal[1]),
		"CRPIX1": f(w.CRPix[0] + 1), "CRPIX2": f(w.CRPix[1] + 1),
		"CD1_1": f(w.CD[0][0]), "CD1_2": f(w.CD[0][1]),
		"CD2_1": f(w.CD[1][0]), "CD2_2": f(w.CD[1][1]),
	}
}
