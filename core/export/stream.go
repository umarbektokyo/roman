package export

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"sort"
)

// PNGStream writes an 8-bit RGB PNG row by row, so a picture far larger than
// memory can be written (the browser's full-resolution export). Pixels are
// quantized exactly as PNG does, and the metadata goes in tEXt chunks the
// same way.
type PNGStream struct {
	w    io.Writer
	W, H int
	rows int
	z    *zlib.Writer
	idat *chunker
	line []byte
}

// NewPNGStream writes the header and metadata of a W × H PNG.
func NewPNGStream(w io.Writer, W, H int, meta map[string]string) (*PNGStream, error) {
	if W <= 0 || H <= 0 {
		return nil, errors.New("png: empty image")
	}
	var head bytes.Buffer
	head.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(W))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(H))
	ihdr[8], ihdr[9] = 8, 2 // 8-bit, truecolour
	writeChunk(&head, "IHDR", ihdr)
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		writeChunk(&head, "tEXt", append(append(latin1(k), 0), latin1(meta[k])...))
	}
	if _, err := w.Write(head.Bytes()); err != nil {
		return nil, err
	}
	s := &PNGStream{w: w, W: W, H: H, idat: &chunker{w: w}, line: make([]byte, 1+3*W)}
	s.idat.buf = bufio.NewWriterSize(s.idat, 1<<20)
	z, err := zlib.NewWriterLevel(s.idat.buf, zlib.BestSpeed)
	if err != nil {
		return nil, err
	}
	s.z = z
	return s, nil
}

// Rows writes whole rows of RGB values in [0, 1], 3 per pixel.
func (s *PNGStream) Rows(pix []float32) error {
	if len(pix)%(3*s.W) != 0 {
		return errors.New("png: partial row")
	}
	for o := 0; o < len(pix); o += 3 * s.W {
		if s.rows == s.H {
			return errors.New("png: too many rows")
		}
		for i, v := range pix[o : o+3*s.W] {
			s.line[1+i] = uint8(math.Round(math.Min(math.Max(float64(v), 0), 1) * 255))
		}
		if _, err := s.z.Write(s.line); err != nil {
			return err
		}
		s.rows++
	}
	return nil
}

// Rows8 writes whole rows already quantized to 8 bits, 3 bytes per pixel.
func (s *PNGStream) Rows8(pix []byte) error {
	if len(pix)%(3*s.W) != 0 {
		return errors.New("png: partial row")
	}
	for o := 0; o < len(pix); o += 3 * s.W {
		if s.rows == s.H {
			return errors.New("png: too many rows")
		}
		copy(s.line[1:], pix[o:o+3*s.W])
		if _, err := s.z.Write(s.line); err != nil {
			return err
		}
		s.rows++
	}
	return nil
}

// Close finishes the image; every row must have been written.
func (s *PNGStream) Close() error {
	if s.rows != s.H {
		return errors.New("png: rows missing")
	}
	if err := s.z.Close(); err != nil {
		return err
	}
	if err := s.idat.buf.Flush(); err != nil {
		return err
	}
	var end bytes.Buffer
	writeChunk(&end, "IEND", nil)
	_, err := s.w.Write(end.Bytes())
	return err
}

// Quantize8 is the 8-bit value PNG writes for v.
func Quantize8(v float32) uint8 {
	return uint8(math.Round(math.Min(math.Max(float64(v), 0), 1) * 255))
}

// chunker turns writes into IDAT chunks.
type chunker struct {
	w   io.Writer
	buf *bufio.Writer
}

func (c *chunker) Write(p []byte) (int, error) {
	var b bytes.Buffer
	writeChunk(&b, "IDAT", p)
	if _, err := c.w.Write(b.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}
