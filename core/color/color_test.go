package color

import (
	"math"
	"testing"
)

func TestWavelengthOrder(t *testing.T) {
	filters := []string{"F213", "F062", "F129", "F087", "F146", "F158", "F184", "F106"}
	got := Order(filters)
	want := []int{1, 3, 7, 2, 4, 5, 6, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v want %v", got, want)
		}
	}
	if w, ok := Wavelength("f999"); !ok || w != 9.99 {
		t.Fatalf("fallback %v %v", w, ok)
	}
	if _, ok := Wavelength("PRISM"); ok {
		t.Fatal("prism should be unknown")
	}
}

func TestWeightsWhiteBalance(t *testing.T) {
	cases := [][]string{
		{"F062", "F087", "F129", "F184"},
		{"F158", "F062"},
		{"B", "G", "R"},
		{"F106", "F129", "F158", "F184", "F213", "F062", "F087"},
	}
	for _, filters := range cases {
		for _, m := range Moods {
			w := Weights(Hues(filters, m), nil)
			var s [3]float64
			for _, row := range w {
				for k := range 3 {
					s[k] += row[k]
				}
			}
			for k := range 3 {
				if math.Abs(s[k]-1) > 1e-9 {
					t.Errorf("%v %s: column %d sums to %f", filters, m.ID, k, s[k])
				}
			}
		}
	}
}

func TestShortIsBlueLongIsRed(t *testing.T) {
	filters := []string{"F184", "F062", "F129"}
	w := Weights(Hues(filters, Moods[0]), nil)
	if !(w[1][2] > w[1][0]) { // F062 bluer than red
		t.Errorf("F062 not blue: %v", w[1])
	}
	if !(w[0][0] > w[0][2]) {
		t.Errorf("F184 not red: %v", w[0])
	}
}

func TestHueRGB(t *testing.T) {
	cases := map[float64][3]float64{0: {1, 0, 0}, 120: {0, 1, 0}, 240: {0, 0, 1}, 60: {1, 1, 0}, -1: {1, 1, 1}}
	for h, want := range cases {
		if got := HueRGB(h); got != want {
			t.Errorf("hue %v: %v want %v", h, got, want)
		}
	}
}
