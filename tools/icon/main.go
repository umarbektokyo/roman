// Command icon draws the app icon: web/icon.svg and the PNG sizes browsers
// and phones ask for, from one geometry. The PNGs are supersampled here, so
// no SVG renderer is needed.
//
//	go run ./tools/icon -o web
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// The mark: Roman's primary mirror seen from the front. One 2.4 m silver
// mirror (silver for the near infrared, NASA), the shadow of the 22-inch
// secondary in the middle, and the six struts that hold it (they give Roman's
// stars their 12 points). The struts leave the hub off-centre, like a
// pinwheel. All lengths in the 64-unit icon space.
const (
	cx, cy   = 32.0, 32.0
	rMirror  = 24.0
	rHub     = 7.4 // central obscuration
	strutW   = 1.5
	strutOff = 2.6 // how far each strut passes from the centre
)

// strutAngles are the struts' directions in degrees (0 = right, clockwise
// because y points down).
var strutAngles = []float64{-90, -30, 30, 90, 150, 210}

type rgb struct{ r, g, b float64 }

func mix(a, b rgb, t float64) rgb {
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}

var bg = rgb{0x07, 0x08, 0x0a}

// silver is the mirror's gradient along (12,10)→(52,56), as in icon.svg.
func silver(x, y float64) rgb {
	dx, dy := 40.0, 46.0
	t := math.Max(0, math.Min(1, ((x-12)*dx+(y-10)*dy)/(dx*dx+dy*dy)))
	a, m, b := rgb{0xff, 0xff, 0xff}, rgb{0xc4, 0xcb, 0xd4}, rgb{0x5a, 0x63, 0x70}
	if t < 0.4 {
		return mix(a, m, t/0.4)
	}
	return mix(m, b, (t-0.4)/0.6)
}

// strut returns the four corners of strut k, from inside the hub to past the rim.
func strut(k int) [4][2]float64 {
	a := strutAngles[k] * math.Pi / 180
	ux, uy := math.Cos(a), math.Sin(a)
	nx, ny := -uy, ux
	var q [4][2]float64
	for i, c := range [4][2]float64{{rHub - 1, strutOff - strutW/2}, {rMirror + 1, strutOff - strutW/2}, {rMirror + 1, strutOff + strutW/2}, {rHub - 1, strutOff + strutW/2}} {
		q[i] = [2]float64{cx + ux*c[0] + nx*c[1], cy + uy*c[0] + ny*c[1]}
	}
	return q
}

func onStrut(x, y float64) bool {
	for _, a := range strutAngles {
		r := a * math.Pi / 180
		ux, uy := math.Cos(r), math.Sin(r)
		px, py := x-cx, y-cy
		t, n := px*ux+py*uy, px*-uy+py*ux
		if t > 0 && math.Abs(n-strutOff) <= strutW/2 {
			return true
		}
	}
	return false
}

func shade(x, y float64, full bool) (rgb, bool) {
	if !full {
		cx, cy := math.Max(14-x, math.Max(0, x-50)), math.Max(14-y, math.Max(0, y-50))
		if cx > 0 && cy > 0 && math.Hypot(cx, cy) > 14 {
			return rgb{}, false
		}
	}
	r := math.Hypot(x-cx, y-cy)
	if r <= rMirror && r >= rHub && !onStrut(x, y) {
		return silver(x, y), true
	}
	return bg, true
}

func render(size int, full bool, scale float64) *image.NRGBA {
	return renderWH(size, size, size, full, scale)
}

// renderWH draws the mark at size px into a w × h canvas, centred.
func renderWH(w, h, size int, full bool, scale float64) *image.NRGBA {
	const ss = 6
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	k := 64 / float64(size)
	offX, offY := float64(w-size)/2, float64(h-size)/2
	for py := 0; py < h; py++ {
		for px := 0; px < w; px++ {
			var sr, sg, sb, n float64
			for j := 0; j < ss; j++ {
				for i := 0; i < ss; i++ {
					ux, uy := (float64(px)-offX+(float64(i)+0.5)/ss)*k, (float64(py)-offY+(float64(j)+0.5)/ss)*k
					if c, ok := shade(32+(ux-32)/scale, 32+(uy-32)/scale, full); ok {
						sr, sg, sb, n = sr+c.r, sg+c.g, sb+c.b, n+1
					}
				}
			}
			if n > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(sr/n + 0.5), uint8(sg/n + 0.5), uint8(sb/n + 0.5), uint8(255*n/(ss*ss) + 0.5)})
			}
		}
	}
	return img
}

// edge returns where the side n of strut k meets the circle of radius r.
func edge(k int, n, r float64) (float64, float64) {
	a := strutAngles[k%len(strutAngles)] * math.Pi / 180
	ux, uy := math.Cos(a), math.Sin(a)
	t := math.Sqrt(r*r - n*n)
	return cx + ux*t - uy*n, cy + uy*t + ux*n
}

// mirrorPath outlines the mirror pieces between neighbouring struts: out
// along one strut's side, round the rim, back along the next strut, round
// the hub. y points down, so increasing angle is clockwise (sweep 1).
func mirrorPath() string {
	var b strings.Builder
	lo, hi := strutOff-strutW/2, strutOff+strutW/2
	for k := range strutAngles {
		x0, y0 := edge(k, hi, rHub)
		x1, y1 := edge(k, hi, rMirror)
		x2, y2 := edge(k+1, lo, rMirror)
		x3, y3 := edge(k+1, lo, rHub)
		fmt.Fprintf(&b, "M%.2f %.2fL%.2f %.2fA%g %g 0 0 1 %.2f %.2fL%.2f %.2fA%g %g 0 0 0 %.2f %.2fZ",
			x0, y0, x1, y1, rMirror, rMirror, x2, y2, x3, y3, rHub, rHub, x0, y0)
	}
	return b.String()
}

// svg writes the same mark as a vector icon.
func svg() string {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
  <!-- Roman's 2.4 m silver primary mirror, the secondary's shadow and its six struts. Drawn by tools/icon; edit there. -->
  <defs>
    <linearGradient id="g" gradientUnits="userSpaceOnUse" x1="12" y1="10" x2="52" y2="56">
      <stop offset="0" stop-color="#ffffff"/><stop offset="0.4" stop-color="#c4cbd4"/><stop offset="1" stop-color="#5a6370"/>
    </linearGradient>
  </defs>
  <rect width="64" height="64" rx="14" fill="#07080a"/>
`)
	// The mirror as six pieces between the struts, so the shape itself is
	// the mirror (web/pfp.js clips pictures to the first group).
	fmt.Fprintf(&b, "  <g fill=\"url(#g)\">\n    <path d=\"%s\"/>\n", mirrorPath())
	b.WriteString("  </g>\n</svg>\n")
	return b.String()
}

func main() {
	out := flag.String("o", "web", "output directory")
	flag.Parse()
	if err := os.WriteFile(filepath.Join(*out, "icon.svg"), []byte(svg()), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("icon.svg")
	for _, s := range []struct {
		name  string
		size  int
		full  bool
		scale float64
	}{{"icon-180.png", 180, true, 1}, {"icon-192.png", 192, false, 1}, {"icon-512.png", 512, false, 1}, {"icon-mask-512.png", 512, true, 0.8}} {
		f, err := os.Create(filepath.Join(*out, s.name))
		if err != nil {
			log.Fatal(err)
		}
		if err := png.Encode(f, render(s.size, s.full, s.scale)); err != nil {
			log.Fatal(err)
		}
		f.Close()
		fmt.Println(s.name)
	}
	// link preview when a page has no picture of its own
	f, err := os.Create(filepath.Join(*out, "og.png"))
	if err != nil {
		log.Fatal(err)
	}
	png.Encode(f, renderWH(1200, 630, 420, true, 1))
	f.Close()
	fmt.Println("og.png")
}
