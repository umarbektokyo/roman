package asdf

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strings"
)

// Encoder collects binary blocks while the caller writes the YAML tree text.
// Usage: tree := fmt.Sprintf("roman:\n  data: %s\n", enc.NDArray(pix, h, w)); enc.WriteTo(w, tree)
type Encoder struct {
	Compress bool // zlib-compress blocks
	blocks   [][]byte
	rawSizes []int
}

// NDArray stores a little-endian block for v ([]float32 or []uint32) and returns
// the YAML flow node that references it.
func (e *Encoder) NDArray(v any, shape ...int) string {
	var buf bytes.Buffer
	dt := ""
	switch s := v.(type) {
	case []float32:
		dt = "float32"
		b := make([]byte, 4*len(s))
		for i, x := range s {
			binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
		}
		buf.Write(b)
	case []uint32:
		dt = "uint32"
		b := make([]byte, 4*len(s))
		for i, x := range s {
			binary.LittleEndian.PutUint32(b[4*i:], x)
		}
		buf.Write(b)
	default:
		panic(fmt.Sprintf("asdf: NDArray of %T", v))
	}
	e.blocks = append(e.blocks, buf.Bytes())
	sh := make([]string, len(shape))
	for i, s := range shape {
		sh[i] = fmt.Sprint(s)
	}
	return fmt.Sprintf("!core/ndarray-1.0.0 {source: %d, datatype: %s, byteorder: little, shape: [%s]}",
		len(e.blocks)-1, dt, strings.Join(sh, ", "))
}

// WriteTo writes the header, tree and blocks. tree is YAML for the root mapping body.
func (e *Encoder) WriteTo(w io.Writer, tree string) error {
	var out bytes.Buffer
	out.WriteString("#ASDF 1.0.0\n#ASDF_STANDARD 1.5.0\n%YAML 1.1\n%TAG ! tag:stsci.edu:asdf/\n--- !core/asdf-1.1.0\n")
	out.WriteString("asdf_library: !core/software-1.0.0 {author: roman app, name: roman/core/asdf, version: 0.1.0}\n")
	out.WriteString(tree)
	if !strings.HasSuffix(tree, "\n") {
		out.WriteByte('\n')
	}
	out.WriteString("...\n")
	for _, data := range e.blocks {
		comp := []byte{0, 0, 0, 0}
		payload := data
		if e.Compress {
			var z bytes.Buffer
			zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
			zw.Write(data)
			zw.Close()
			payload = z.Bytes()
			copy(comp, "zlib")
		}
		h := make([]byte, 6+48)
		copy(h, blockMagic)
		binary.BigEndian.PutUint16(h[4:], 48)
		// flags h[6:10] = 0, compression h[10:14]
		copy(h[10:14], comp)
		binary.BigEndian.PutUint64(h[14:], uint64(len(payload))) // allocated
		binary.BigEndian.PutUint64(h[22:], uint64(len(payload))) // used
		binary.BigEndian.PutUint64(h[30:], uint64(len(data)))    // data (uncompressed)
		// checksum h[38:54] left zero = not computed
		out.Write(h)
		out.Write(payload)
	}
	_, err := w.Write(out.Bytes())
	return err
}
