package asdf

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	for _, compress := range []bool{false, true} {
		pix := []float32{0, 1.5, -2, float32(math.NaN()), 1e6, 3.25}
		dq := []uint32{0, 1, 0, 0, 2048, 0}
		var e Encoder
		e.Compress = compress
		tree := "roman:\n  meta:\n    instrument: {optical_element: F158}\n    exposure: {start_time: 2026-12-07T20:30:00}\n" +
			"  data: " + e.NDArray(pix, 2, 3) + "\n  dq: " + e.NDArray(dq, 2, 3) + "\n"
		var buf bytes.Buffer
		if err := e.WriteTo(&buf, tree); err != nil {
			t.Fatal(err)
		}
		f, err := Parse(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if f.NumBlocks() != 2 {
			t.Fatalf("blocks %d", f.NumBlocks())
		}
		if got := String(f.Tree, "roman.meta.instrument.optical_element"); got != "F158" {
			t.Fatalf("filter %q", got)
		}
		a, err := f.ReadArray("roman.data")
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Shape) != 2 || a.Shape[0] != 2 || a.Shape[1] != 3 {
			t.Fatalf("shape %v", a.Shape)
		}
		for i, v := range a.Float32() {
			if !(v == pix[i] || (math.IsNaN(float64(v)) && math.IsNaN(float64(pix[i])))) {
				t.Fatalf("pix[%d]=%v want %v", i, v, pix[i])
			}
		}
		d, err := f.ReadArray("roman.dq")
		if err != nil || d.Float32()[4] != 2048 {
			t.Fatalf("dq %v %v", err, d)
		}
		if desc := strings.Join(f.Describe(4), "\n"); !strings.Contains(desc, "roman.data  ndarray float32 shape=[2,3]") {
			t.Fatalf("describe:\n%s", desc)
		}
	}
}

// A hand-built file in the style the Python asdf library writes: big-endian
// int16 inside an astropy quantity, with a block index after the blocks.
func TestQuantityBigEndian(t *testing.T) {
	data := make([]byte, 8)
	for i, v := range []int16{-3, 7, 0, 300} {
		binary.BigEndian.PutUint16(data[2*i:], uint16(v))
	}
	var b bytes.Buffer
	b.WriteString(`#ASDF 1.0.0
#ASDF_STANDARD 1.5.0
%YAML 1.1
%TAG ! tag:stsci.edu:asdf/
--- !core/asdf-1.1.0
roman: !<asdf://stsci.edu/datamodels/roman/tags/wfi_image-1.0.0>
  data: !unit/quantity-1.1.0
    unit: !unit/unit-1.0.0 DN
    value: !core/ndarray-1.0.0
      source: 0
      datatype: int16
      byteorder: big
      shape: [2, 2]
...
`)
	h := make([]byte, 54)
	copy(h, blockMagic)
	binary.BigEndian.PutUint16(h[4:], 48)
	binary.BigEndian.PutUint64(h[14:], 16) // allocated > used: padding
	binary.BigEndian.PutUint64(h[22:], 8)
	binary.BigEndian.PutUint64(h[30:], 8)
	b.Write(h)
	b.Write(data)
	b.Write(make([]byte, 8))
	b.WriteString("#ASDF BLOCK INDEX\n%YAML 1.1\n--- [123]\n...\n")

	f, err := Parse(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	a, err := f.ReadArray("roman.data")
	if err != nil {
		t.Fatal(err)
	}
	want := []float32{-3, 7, 0, 300}
	for i, v := range a.Float32() {
		if v != want[i] {
			t.Fatalf("got %v", a.Float32())
		}
	}
	if a.Unit != "DN" {
		t.Fatalf("unit %q", a.Unit)
	}
}

func TestErrors(t *testing.T) {
	if _, err := Parse([]byte("SIMPLE  = T")); err == nil {
		t.Fatal("expected error for FITS input")
	}
	f, err := Parse([]byte("#ASDF 1.0.0\n%YAML 1.1\n--- \nroman: {data: !core/ndarray-1.0.0 {source: 0, datatype: float32, shape: [1]}}\n...\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadArray("roman.data"); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("want out of range, got %v", err)
	}
	if _, err := f.ReadArray("roman.nope"); err == nil {
		t.Fatal("want missing error")
	}
}

// Files written by the reference Python asdf library (see testdata/README).
func TestPythonFixtures(t *testing.T) {
	for _, name := range []string{"raw", "zlib", "bzp2"} {
		raw, err := os.ReadFile("testdata/python_" + name + ".asdf")
		if err != nil {
			t.Fatal(err)
		}
		f, err := Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := String(f.Tree, "roman.meta.instrument.optical_element"); got != "F106" {
			t.Fatalf("%s: filter %q", name, got)
		}
		for _, path := range []string{"roman.data", "roman.be"} {
			a, err := f.ReadArray(path)
			if err != nil {
				t.Fatalf("%s %s: %v", name, path, err)
			}
			for i, v := range a.Float32() {
				if want := float32(i)*1.5 - 2; v != want {
					t.Fatalf("%s %s[%d]=%v want %v", name, path, i, v, want)
				}
			}
		}
		dq, err := f.ReadArray("roman.dq")
		if err != nil || dq.Float32()[6] != 2048 {
			t.Fatalf("%s dq: %v", name, err)
		}
	}
}
