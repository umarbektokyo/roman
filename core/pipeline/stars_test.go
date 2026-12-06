package pipeline

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/umarbektokyo/roman/core/source"
)

func TestSlideMatchesBruteForce(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{1, 2, 7, 50} {
		for _, r := range []int{1, 3, 8} {
			line := make([]float32, n)
			for i := range line {
				line[i] = rng.Float32()
			}
			for _, isMax := range []bool{false, true} {
				out := make([]float32, n)
				slide(line, out, r, isMax, newLineBuf(n, r))
				for i := range n {
					want := line[i]
					for j := max(0, i-r); j <= min(n-1, i+r); j++ {
						if isMax {
							want = max(want, line[j])
						} else {
							want = min(want, line[j])
						}
					}
					if out[i] != want {
						t.Fatalf("n=%d r=%d max=%v i=%d: %g want %g", n, r, isMax, i, out[i], want)
					}
				}
			}
		}
	}
}

// A star on a smooth gradient goes away; the gradient and the noise stay.
func TestStarless(t *testing.T) {
	const W, H = 64, 64
	rng := rand.New(rand.NewPCG(3, 4))
	pix := make([]float32, W*H)
	for y := range H {
		for x := range W {
			pix[y*W+x] = float32(0.02*float64(x) + rng.NormFloat64()) // σ = 1 noise on a ramp
		}
	}
	clean := append([]float32(nil), pix...)
	for y := range H {
		for x := range W {
			d2 := float64((x-32)*(x-32) + (y-30)*(y-30))
			pix[y*W+x] += float32(400 * math.Exp(-d2/(2*1.2*1.2))) // a bright star, σ_psf 1.2 px
		}
	}
	pix[5*W+5] = float32(math.NaN())
	p := &Prepared{Frame: &source.Frame{W: W, H: H, Channels: []source.Channel{{Pix: pix}}}, Stats: []Stats{{Median: 0.6, Sigma: 1}}}
	s := p.Starless()[0]
	if got := s[30*W+32] - clean[30*W+32]; math.Abs(float64(got)) > 6 {
		t.Errorf("star core left: %g above the clean value", got)
	}
	changed := 0
	for i := range s {
		if i == 5*W+5 {
			if s[i] == s[i] {
				t.Error("gap filled")
			}
			continue
		}
		if math.Abs(float64(s[i]-pix[i])) > 0.3 { // 0.3σ
			d := math.Hypot(float64(i%W-32), float64(i/W-30))
			if d > 8 {
				changed++
			}
		}
	}
	if changed > W*H/100 {
		t.Errorf("%d pixels changed away from the star (noise should stay)", changed)
	}
	if &p.Starless()[0][0] != &s[0] {
		t.Error("not cached")
	}
}
