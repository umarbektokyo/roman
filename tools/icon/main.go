// Command icon rasterizes the app icon (web/icon.svg) to the PNG sizes
// browsers and phones ask for. The shapes are drawn here from the same
// geometry, supersampled, so no SVG renderer is needed.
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
)

// segments: centre x, centre y, rotation in degrees, in the 64-unit icon
// space; the WFI's 18 detectors at their real focal-plane positions
// (STScI pysiaf, PRDOPSRSOC-016, rolled so the columns stand upright).
// Must match icon.svg and web/avatar.js.
var segments = [][3]float64{
	{11.84, 20.95, 0},
	{11.79, 29.72, 0},
	{11.73, 37.43, 0},
	{19.89, 24.89, 0},
	{19.87, 33.61, 0},
	{19.86, 41.39, 0},
	{27.98, 26.53, 0},
	{27.95, 35.23, 0},
	{27.94, 43.03, 0},
	{36.07, 26.53, 0},
	{36.05, 35.25, 0},
	{36.03, 43.05, 0},
	{44.16, 24.96, 0},
	{44.14, 33.69, 0},
	{44.12, 41.46, 0},
	{52.23, 21.07, 0},
	{52.23, 29.83, 0},
	{52.27, 37.55, 0},
}

const side, corner = 7.0, 0.5

type rgb struct{ r, g, b float64 }

func mix(a, b rgb, t float64) rgb {
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}

// gold is the icon's gradient along (10,12)→(54,54).
func gold(x, y float64) rgb {
	dx, dy := 44.0, 42.0
	t := math.Max(0, math.Min(1, ((x-10)*dx+(y-12)*dy)/(dx*dx+dy*dy)))
	a, m, b := rgb{0xfb, 0xe7, 0xa1}, rgb{0xe0, 0xad, 0x4a}, rgb{0x8f, 0x5a, 0x1d}
	if t < 0.45 {
		return mix(a, m, t/0.45)
	}
	return mix(m, b, (t-0.45)/0.55)
}

// inSegment reports whether (x, y) is on a segment, and where inside it
// (0 at the top-left corner, 1 at the bottom-right) for the sheen.
func inSegment(x, y float64) (bool, float64) {
	for _, s := range segments {
		a := -s[2] * math.Pi / 180
		px, py := x-s[0], y-s[1]
		u, v := px*math.Cos(a)-py*math.Sin(a), px*math.Sin(a)+py*math.Cos(a)
		h := side/2 - corner
		qx, qy := math.Max(math.Abs(u)-h, 0), math.Max(math.Abs(v)-h, 0)
		if math.Hypot(qx, qy) <= corner {
			return true, math.Max(0, math.Min(1, (u+v)/(2*side)+0.5))
		}
	}
	return false, 0
}

func shade(x, y float64, full bool) (rgb, bool) {
	if !full {
		cx, cy := math.Max(14-x, math.Max(0, x-50)), math.Max(14-y, math.Max(0, y-50))
		if cx > 0 && cy > 0 && math.Hypot(cx, cy) > 14 {
			return rgb{}, false
		}
	}
	if ok, t := inSegment(x, y); ok {
		return mix(gold(x, y), rgb{255, 255, 255}, 0.55*math.Max(0, 1-t/0.5)), true
	}
	return rgb{0x07, 0x08, 0x0a}, true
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

func main() {
	out := flag.String("o", "web", "output directory")
	flag.Parse()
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
