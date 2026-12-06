// Command icon rasterizes the app icon (web/icon.svg) to the PNG sizes
// browsers and phones ask for. The shapes are drawn here directly from the
// same geometry, supersampled, so no SVG renderer is needed.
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

type rgb struct{ r, g, b float64 }

var (
	bg     = rgb{0x07, 0x08, 0x0a}
	ink    = rgb{0xe6, 0xe8, 0xec}
	accent = rgb{0xa9, 0xc4, 0xff}
)

func mix(a, b rgb, t float64) rgb {
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}

// segDist is the distance from p to the segment a–b.
func segDist(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := math.Max(0, math.Min(1, ((px-ax)*dx+(py-ay)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(px-ax-t*dx, py-ay-t*dy)
}

// shade returns the colour at (x, y) in the 64-unit icon space, or ok=false
// outside the rounded square (transparent).
func shade(x, y float64, full bool) (rgb, bool) {
	// rounded square, rx 14 (full-bleed when the platform masks it itself)
	if !full {
		cx, cy := math.Max(14-x, math.Max(0, x-50)), math.Max(14-y, math.Max(0, y-50))
		if math.Hypot(cx, cy) > 14 && cx > 0 && cy > 0 {
			return rgb{}, false
		}
	}
	c := bg
	r := math.Hypot(x-30, y-34)
	if r <= 21 { // mirror, radial gradient centred up and left
		t := math.Min(1, math.Hypot(x-(30-21+0.42*42), y-(34-21+0.38*42))/(0.7*42))
		c = mix(rgb{0x2a, 0x34, 0x47}, rgb{0x0c, 0x10, 0x17}, t)
	}
	line := func(d, w float64, col rgb, a float64) {
		if d <= w/2 {
			c = mix(c, col, a)
		}
	}
	line(math.Abs(r-14), 0.9, ink, 0.18)
	line(math.Abs(r-21), 1.5, ink, 1)
	// glint: an arc of radius 17 on the upper left of the mirror
	if a := math.Atan2(y-34, x-30) * 180 / math.Pi; a > -152 && a < -117 {
		line(math.Abs(r-17), 1.1, rgb{255, 255, 255}, 0.35)
	}
	for _, s := range [][4]float64{{30, 28, 30, 13}, {35.2, 37, 48.2, 44.5}, {24.8, 37, 11.8, 44.5}} {
		line(segDist(x, y, s[0], s[1], s[2], s[3]), 1, ink, 1)
	}
	if r <= 5.5 {
		c = bg
	}
	line(math.Abs(r-5.5), 1.3, ink, 1)
	for _, s := range [][4]float64{{52, 5.5, 52, 18.5}, {46.4, 8.75, 57.6, 15.25}, {46.4, 15.25, 57.6, 8.75}} {
		line(segDist(x, y, s[0], s[1], s[2], s[3]), 1.1, accent, 1)
	}
	if math.Hypot(x-52, y-12) <= 1.7 {
		c = accent
	}
	return c, true
}

func render(size int, full bool, scale float64) *image.NRGBA {
	const ss = 6
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	k := 64 / float64(size)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var sr, sg, sb, n float64
			for j := 0; j < ss; j++ {
				for i := 0; i < ss; i++ {
					ux, uy := (float64(px)+(float64(i)+0.5)/ss)*k, (float64(py)+(float64(j)+0.5)/ss)*k
					c, ok := shade(32+(ux-32)/scale, 32+(uy-32)/scale, full)
					if ok {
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
	}{{"icon-180.png", 180, true, 1}, {"icon-192.png", 192, false, 1}, {"icon-512.png", 512, false, 1}, {"icon-mask-512.png", 512, true, 0.78}} {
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
}
