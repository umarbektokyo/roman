package asdf

import (
	"bytes"
	"os"
	"testing"
)

// A real lz4 block (block 40, a metadata table, 1572 bytes decoded) cut from
// r01083_p_v03005001002001_083m06x44y57_f062_coadd.asdf, MAST, 2026-12-09.
func TestLZ4RealBlock(t *testing.T) {
	src, err := os.ReadFile("testdata/real_lz4_block.bin")
	if err != nil {
		t.Fatal(err)
	}
	out, err := lz4Blocks(src, 1572)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1572 {
		t.Fatalf("decoded %d bytes", len(out))
	}
	if _, err := lz4Blocks(src[:len(src)-3], 1572); err == nil {
		t.Error("a truncated block decoded without error")
	}
}

// Overlapping matches (offset < length) must repeat bytes, as in run-length data.
func TestLZ4Overlap(t *testing.T) {
	// literal "ab", then a match of 10 at offset 2, then 5 final literals
	blk := []byte{0x26, 'a', 'b', 2, 0, 0x50, 'c', 'd', 'e', 'f', 'g'}
	out, err := lz4Block(nil, blk, 17)
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("abababababababcdefg"[:12] + "cdefg"); !bytes.Equal(out, want) {
		t.Errorf("got %q want %q", out, want)
	}
}
