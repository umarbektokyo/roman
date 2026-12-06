package export

import (
	"image"
	"image/jpeg"
	"io"
	"math"
)

// Fit returns img box-averaged down so its longer side is at most max
// (unchanged if it already fits). Area averaging keeps faint galaxies and
// noise honest when shrinking a lot.
func Fit(img RGB, max int) RGB {
	long := img.W
	if img.H > long {
		long = img.H
	}
	if long <= max || max <= 0 {
		return img
	}
	s := float64(long) / float64(max)
	w := int(math.Round(float64(img.W) / s))
	h := int(math.Round(float64(img.H) / s))
	w, h = maxInt(w, 1), maxInt(h, 1)
	out := RGB{W: w, H: h, Pix: make([]float32, 3*w*h)}
	sx, sy := float64(img.W)/float64(w), float64(img.H)/float64(h)
	for y := range h {
		y0, y1 := int(float64(y)*sy), int(math.Ceil(float64(y+1)*sy))
		for x := range w {
			x0, x1 := int(float64(x)*sx), int(math.Ceil(float64(x+1)*sx))
			var r, g, b float32
			n := float32(0)
			for yy := y0; yy < y1 && yy < img.H; yy++ {
				for xx := x0; xx < x1 && xx < img.W; xx++ {
					i := 3 * (yy*img.W + xx)
					r, g, b, n = r+img.Pix[i], g+img.Pix[i+1], b+img.Pix[i+2], n+1
				}
			}
			o := 3 * (y*w + x)
			out.Pix[o], out.Pix[o+1], out.Pix[o+2] = r/n, g/n, b/n
		}
	}
	return out
}

// JPEG writes img as a baseline JPEG (values 0..1, like PNG).
func JPEG(w io.Writer, img RGB, quality int) error {
	m := image.NewRGBA(image.Rect(0, 0, img.W, img.H))
	for i := range img.W * img.H {
		for c := range 3 {
			v := float64(img.Pix[3*i+c])
			if !(v > 0) {
				v = 0
			} else if v > 1 {
				v = 1
			}
			m.Pix[4*i+c] = uint8(math.Round(v * 255))
		}
		m.Pix[4*i+3] = 255
	}
	return jpeg.Encode(w, m, &jpeg.Options{Quality: quality})
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
