// Package asdf is a minimal reader and writer for ASDF files
// (https://asdf-standard.readthedocs.io): a YAML tree followed by binary blocks.
//
// Supported: ndarray references to internal blocks (source: int), any
// contiguous numeric dtype, both byte orders, zlib, bzip2 and lz4 block
// compression, astropy quantity wrappers (value + unit).
// Not supported: strided arrays, external or inline arrays.
// Those return a clear error so we learn about them from real files.
package asdf

import (
	"bytes"
	"compress/bzip2"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"go.yaml.in/yaml/v3"
)

var blockMagic = []byte{0xd3, 'B', 'L', 'K'}

// File is a parsed ASDF file. Binary blocks are read on demand, so a File
// opened over a ranged network reader only fetches the arrays it reads.
type File struct {
	Tree   *yaml.Node // the document's root mapping
	blocks []block
	r      io.ReaderAt
}

type block struct {
	compression string
	dataStart   int64
	usedSize    int64
	dataSize    int64
}

// Parse reads an ASDF file held in memory.
func Parse(raw []byte) (*File, error) { return Open(bytes.NewReader(raw), int64(len(raw))) }

// Open reads the tree and the block headers of an ASDF file of the given
// size. Reads are sequential and small until an array is read.
func Open(r io.ReaderAt, size int64) (*File, error) {
	// the YAML tree: read in growing chunks until the first block magic
	var head []byte
	firstBlock := -1
	for chunk := int64(64 << 10); ; chunk *= 2 {
		n := min(chunk, size)
		head = make([]byte, n)
		if _, err := r.ReadAt(head, 0); err != nil && err != io.EOF {
			return nil, err
		}
		if !bytes.HasPrefix(head, []byte("#ASDF ")) {
			return nil, errors.New("asdf: missing #ASDF header")
		}
		if firstBlock = bytes.Index(head, blockMagic); firstBlock >= 0 || n == size {
			break
		}
		if n > 256<<20 {
			return nil, errors.New("asdf: tree larger than 256 MB")
		}
	}
	yamlEnd := len(head)
	if firstBlock >= 0 {
		yamlEnd = firstBlock
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(head[:yamlEnd], &doc); err != nil {
		return nil, fmt.Errorf("asdf: yaml tree: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, errors.New("asdf: empty tree")
	}
	f := &File{Tree: doc.Content[0], r: r}
	hdr := make([]byte, 6+48)
	for off := int64(firstBlock); off >= 0 && off+int64(len(hdr)) <= size; {
		if _, err := r.ReadAt(hdr, off); err != nil && err != io.EOF {
			return nil, err
		}
		if !bytes.Equal(hdr[:4], blockMagic) {
			break // the block index or padding
		}
		hsize := int64(binary.BigEndian.Uint16(hdr[4:]))
		h := hdr[6:]
		if hsize < 48 {
			return nil, fmt.Errorf("asdf: bad block header at %d", off)
		}
		b := block{
			compression: strings.TrimRight(string(h[4:8]), "\x00"),
			dataStart:   off + 6 + hsize,
			usedSize:    int64(binary.BigEndian.Uint64(h[16:])),
			dataSize:    int64(binary.BigEndian.Uint64(h[24:])),
		}
		alloc := int64(binary.BigEndian.Uint64(h[8:]))
		if b.dataStart+b.usedSize > size {
			return nil, fmt.Errorf("asdf: block %d truncated", len(f.blocks))
		}
		f.blocks = append(f.blocks, b)
		off = b.dataStart + alloc
	}
	return f, nil
}

// NumBlocks is the number of binary blocks found.
func (f *File) NumBlocks() int { return len(f.blocks) }

// BlockCompression is the compression label of block i ("" for none).
func (f *File) BlockCompression(i int) string { return f.blocks[i].compression }

// BlockSize is the stored (possibly compressed) size of block i.
func (f *File) BlockSize(i int) int64 { return f.blocks[i].usedSize }

func (f *File) blockData(i int) ([]byte, error) {
	if i < 0 || i >= len(f.blocks) {
		return nil, fmt.Errorf("asdf: block %d out of range (have %d)", i, len(f.blocks))
	}
	b := f.blocks[i]
	data := make([]byte, b.usedSize)
	if _, err := f.r.ReadAt(data, b.dataStart); err != nil && err != io.EOF {
		return nil, fmt.Errorf("asdf: read block %d: %w", i, err)
	}
	var r io.Reader
	switch b.compression {
	case "":
		return data, nil
	case "zlib":
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		r = zr
	case "bzp2":
		r = bzip2.NewReader(bytes.NewReader(data))
	case "lz4":
		out, err := lz4Blocks(data, b.dataSize)
		if err != nil {
			return nil, fmt.Errorf("asdf: block %d: %w", i, err)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("asdf: block %d uses unsupported compression %q", i, b.compression)
	}
	out := make([]byte, 0, b.dataSize)
	buf := bytes.NewBuffer(out)
	if _, err := io.Copy(buf, r); err != nil {
		return nil, fmt.Errorf("asdf: decompress block %d: %w", i, err)
	}
	return buf.Bytes(), nil
}

// Lookup follows a dotted path of mapping keys ("roman.meta.exposure").
// It returns nil if any step is missing.
func Lookup(n *yaml.Node, path string) *yaml.Node {
	for _, key := range strings.Split(path, ".") {
		n = child(n, key)
		if n == nil {
			return nil
		}
	}
	return n
}

func child(n *yaml.Node, key string) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			v := n.Content[i+1]
			for v.Kind == yaml.AliasNode {
				v = v.Alias
			}
			return v
		}
	}
	return nil
}

// String returns the scalar at path, or "".
func String(n *yaml.Node, path string) string {
	if v := Lookup(n, path); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

// Array is a decoded numeric ndarray.
type Array struct {
	Shape    []int
	Datatype string
	Unit     string
	Values   []float64 // only filled by Float64; Float32 is the usual path
	f32      []float32
}

// Float32 returns the array values as float32, row-major.
func (a *Array) Float32() []float32 { return a.f32 }

// IsNDArray reports whether n looks like an ndarray (or a quantity wrapping one).
func IsNDArray(n *yaml.Node) bool {
	n = unwrapQuantity(n)
	return n != nil && strings.Contains(n.Tag, "ndarray")
}

func unwrapQuantity(n *yaml.Node) *yaml.Node {
	if n != nil && strings.Contains(n.Tag, "quantity") {
		if v := child(n, "value"); v != nil {
			return v
		}
	}
	return n
}

// ReadArray decodes the ndarray at path into float32.
func (f *File) ReadArray(path string) (*Array, error) {
	n := Lookup(f.Tree, path)
	if n == nil {
		return nil, fmt.Errorf("asdf: no %s in tree", path)
	}
	unit := ""
	if strings.Contains(n.Tag, "quantity") {
		unit = String(n, "unit")
		if u := child(n, "unit"); u != nil && unit == "" {
			unit = u.Value
		}
	}
	n = unwrapQuantity(n)
	if !strings.Contains(n.Tag, "ndarray") {
		return nil, fmt.Errorf("asdf: %s is %q, not an ndarray", path, n.Tag)
	}
	var spec struct {
		Source    any    `yaml:"source"`
		Datatype  any    `yaml:"datatype"`
		ByteOrder string `yaml:"byteorder"`
		Shape     []any  `yaml:"shape"`
		Offset    int    `yaml:"offset"`
		Strides   []int  `yaml:"strides"`
	}
	if err := n.Decode(&spec); err != nil {
		return nil, fmt.Errorf("asdf: %s: %w", path, err)
	}
	src, ok := spec.Source.(int)
	if !ok {
		return nil, fmt.Errorf("asdf: %s: external/inline source %v not supported", path, spec.Source)
	}
	dt, ok := spec.Datatype.(string)
	if !ok {
		return nil, fmt.Errorf("asdf: %s: structured datatype %v not supported", path, spec.Datatype)
	}
	size, ok := dtypeSize[dt]
	if !ok {
		return nil, fmt.Errorf("asdf: %s: datatype %q not supported", path, dt)
	}
	shape := make([]int, len(spec.Shape))
	count := 1
	for i, s := range spec.Shape {
		v, ok := s.(int)
		if !ok {
			return nil, fmt.Errorf("asdf: %s: streamed shape %v not supported", path, s)
		}
		shape[i] = v
		count *= v
	}
	if spec.Strides != nil {
		want := size
		for i := len(shape) - 1; i >= 0; i-- {
			if spec.Strides[i] != want {
				return nil, fmt.Errorf("asdf: %s: non-contiguous strides %v not supported", path, spec.Strides)
			}
			want *= shape[i]
		}
	}
	data, err := f.blockData(src)
	if err != nil {
		return nil, err
	}
	need := spec.Offset + count*size
	if len(data) < need {
		return nil, fmt.Errorf("asdf: %s: block has %d bytes, need %d", path, len(data), need)
	}
	var bo binary.ByteOrder = binary.LittleEndian
	if spec.ByteOrder == "big" {
		bo = binary.BigEndian
	}
	out := make([]float32, count)
	decode(out, data[spec.Offset:], dt, bo)
	return &Array{Shape: shape, Datatype: dt, Unit: unit, f32: out}, nil
}

var dtypeSize = map[string]int{
	"int8": 1, "uint8": 1, "int16": 2, "uint16": 2, "int32": 4, "uint32": 4,
	"int64": 8, "uint64": 8, "float32": 4, "float64": 8,
}

func decode(out []float32, b []byte, dt string, bo binary.ByteOrder) {
	for i := range out {
		switch dt {
		case "int8":
			out[i] = float32(int8(b[i]))
		case "uint8":
			out[i] = float32(b[i])
		case "int16":
			out[i] = float32(int16(bo.Uint16(b[2*i:])))
		case "uint16":
			out[i] = float32(bo.Uint16(b[2*i:]))
		case "int32":
			out[i] = float32(int32(bo.Uint32(b[4*i:])))
		case "uint32":
			out[i] = float32(bo.Uint32(b[4*i:]))
		case "int64":
			out[i] = float32(int64(bo.Uint64(b[8*i:])))
		case "uint64":
			out[i] = float32(bo.Uint64(b[8*i:]))
		case "float32":
			out[i] = math.Float32frombits(bo.Uint32(b[4*i:]))
		case "float64":
			out[i] = float32(math.Float64frombits(bo.Uint64(b[8*i:])))
		}
	}
}

// Describe lists every ndarray in the tree with its path, dtype and shape,
// plus scalar leaves up to maxDepth. It is the first thing to run on a new file.
func (f *File) Describe(maxDepth int) []string {
	var out []string
	var walk func(n *yaml.Node, path string, depth int)
	walk = func(n *yaml.Node, path string, depth int) {
		if n.Kind == yaml.AliasNode {
			n = n.Alias
		}
		if IsNDArray(n) {
			a := unwrapQuantity(n)
			out = append(out, fmt.Sprintf("%s  ndarray %s shape=%s byteorder=%s source=%s  tag=%s",
				path, String(a, "datatype"), flow(child(a, "shape")), String(a, "byteorder"), String(a, "source"), n.Tag))
			return
		}
		switch n.Kind {
		case yaml.MappingNode:
			if depth > maxDepth {
				out = append(out, path+"  {…}  tag="+n.Tag)
				return
			}
			for i := 0; i+1 < len(n.Content); i += 2 {
				p := n.Content[i].Value
				if path != "" {
					p = path + "." + p
				}
				walk(n.Content[i+1], p, depth+1)
			}
		case yaml.SequenceNode:
			out = append(out, fmt.Sprintf("%s  [%d items]", path, len(n.Content)))
		case yaml.ScalarNode:
			v := n.Value
			if len(v) > 60 {
				v = v[:60] + "…"
			}
			out = append(out, path+" = "+v)
		}
	}
	walk(f.Tree, "", 0)
	for i, b := range f.blocks {
		out = append(out, fmt.Sprintf("block %d compression=%q used=%d data=%d", i, b.compression, b.usedSize, b.dataSize))
	}
	return out
}

func flow(n *yaml.Node) string {
	if n == nil {
		return "?"
	}
	parts := make([]string, len(n.Content))
	for i, c := range n.Content {
		parts[i] = c.Value
	}
	return "[" + strings.Join(parts, ",") + "]"
}
