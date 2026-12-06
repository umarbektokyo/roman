package export

import (
	"errors"
	"image"
)

// Mount places img on a plate (a picture drawn around it, such as an info
// strip) at x, y. The image's own pixels are copied exactly; only the plate
// around them comes from the 8-bit picture. The plate must contain the image.
func Mount(plate image.Image, img RGB, x, y int) (RGB, error) {
	b := plate.Bounds()
	W, H := b.Dx(), b.Dy()
	if x < 0 || y < 0 || x+img.W > W || y+img.H > H {
		return RGB{}, errors.New("the image does not fit inside the plate")
	}
	if W*H > 400<<20/12 {
		return RGB{}, errors.New("plate too large")
	}
	out := RGB{W: W, H: H, Pix: make([]float32, 3*W*H)}
	for py := 0; py < H; py++ {
		for px := 0; px < W; px++ {
			r, g, bl, _ := plate.At(b.Min.X+px, b.Min.Y+py).RGBA()
			i := 3 * (py*W + px)
			out.Pix[i], out.Pix[i+1], out.Pix[i+2] = float32(r)/65535, float32(g)/65535, float32(bl)/65535
		}
	}
	for iy := 0; iy < img.H; iy++ {
		copy(out.Pix[3*((y+iy)*W+x):3*((y+iy)*W+x+img.W)], img.Pix[3*iy*img.W:3*(iy+1)*img.W])
	}
	return out, nil
}
