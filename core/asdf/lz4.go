package asdf

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// lz4Blocks decodes the asdf library's lz4 framing: a run of chunks, each a
// 4-byte big-endian chunk length, then an lz4 "block" as python-lz4 writes it
// with store_size: a 4-byte little-endian decoded size and the compressed block.
// (Checked against real Roman L3 coadds from MAST; see docs/DATA_NOTES.md.)
func lz4Blocks(src []byte, want int64) ([]byte, error) {
	out := make([]byte, 0, want)
	for len(src) > 0 {
		if len(src) < 8 {
			return nil, errors.New("lz4: truncated chunk header")
		}
		n := int(binary.BigEndian.Uint32(src))
		if n < 4 || 4+n > len(src) {
			return nil, fmt.Errorf("lz4: chunk length %d past the end (%d left)", n, len(src)-4)
		}
		chunk := src[4 : 4+n]
		size := int(binary.LittleEndian.Uint32(chunk))
		var err error
		if out, err = lz4Block(out, chunk[4:], size); err != nil {
			return nil, err
		}
		src = src[4+n:]
	}
	if want > 0 && int64(len(out)) != want {
		return nil, fmt.Errorf("lz4: decoded %d bytes, want %d", len(out), want)
	}
	return out, nil
}

// lz4Block appends one decoded lz4 block (the raw block format, no frame) to dst.
func lz4Block(dst, src []byte, size int) ([]byte, error) {
	start := len(dst)
	for i := 0; i < len(src); {
		tok := src[i]
		i++
		lit := int(tok >> 4)
		if lit == 15 {
			for {
				if i >= len(src) {
					return nil, errors.New("lz4: truncated literal length")
				}
				b := src[i]
				i++
				lit += int(b)
				if b != 255 {
					break
				}
			}
		}
		if i+lit > len(src) {
			return nil, errors.New("lz4: literals past the end")
		}
		dst = append(dst, src[i:i+lit]...)
		i += lit
		if i == len(src) { // the last sequence has literals only
			break
		}
		if i+2 > len(src) {
			return nil, errors.New("lz4: truncated offset")
		}
		off := int(src[i]) | int(src[i+1])<<8
		i += 2
		if off == 0 || off > len(dst)-start {
			return nil, fmt.Errorf("lz4: bad offset %d", off)
		}
		ml := int(tok&15) + 4
		if tok&15 == 15 {
			for {
				if i >= len(src) {
					return nil, errors.New("lz4: truncated match length")
				}
				b := src[i]
				i++
				ml += int(b)
				if b != 255 {
					break
				}
			}
		}
		p := len(dst) - off
		for k := 0; k < ml; k++ { // byte by byte: matches may overlap themselves
			dst = append(dst, dst[p+k])
		}
	}
	if len(dst)-start != size {
		return nil, fmt.Errorf("lz4: block decoded to %d bytes, header says %d", len(dst)-start, size)
	}
	return dst, nil
}
