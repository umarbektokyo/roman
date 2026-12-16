package source

import (
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/umarbektokyo/roman/core/half"
)

// The plane cache keeps downloaded science planes on disk as <base>.f16, our
// own format (not Roman's): the 4 bytes "RF16", a little-endian float32
// scale, then one little-endian binary16 per pixel holding value/scale, NaN
// for no data. The scale is a power of two that puts the largest value near
// 32768, so every value keeps binary16's 11 significant bits (a step of
// 1/2048 of the value). Measured on 58 real coadds (Dec 2026): the rounding
// noise is at most 9 % of the pixel noise (median 3.5 %), which adds under
// 0.5 % to the noise. A stack has less noise, so up to about 1.6 % there.
// That is half of float32 on disk and in reading. Planes cached as float32 (<base>.f32) by earlier versions are
// converted the first time they are read.

const planeMagic = "RF16"

// savePlane writes pix to <base>.f16 and rounds pix in place to the values
// stored, so a fresh download looks exactly like every later reopening.
func savePlane(base string, pix []float32) error {
	maxAbs := float32(0)
	for _, v := range pix {
		if v == v && !math.IsInf(float64(v), 0) {
			maxAbs = max(maxAbs, v, -v)
		}
	}
	scale := float32(1)
	if maxAbs > 0 {
		_, e := math.Frexp(float64(maxAbs) / 32768)
		scale = float32(math.Ldexp(1, e))
	}
	inv := 1 / scale
	out := make([]byte, 8+2*len(pix))
	copy(out, planeMagic)
	binary.LittleEndian.PutUint32(out[4:], math.Float32bits(scale))
	for i, v := range pix {
		h := half.From(v * inv)
		binary.LittleEndian.PutUint16(out[8+2*i:], h)
		pix[i] = half.To(h) * scale
	}
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return err
	}
	return writeAtomic(base+".f16", out)
}

// loadPlane reads <base>.f16 holding n pixels, converting an old <base>.f32
// if that is what is there. It marks the file as just used, for trimCache.
func loadPlane(base string, n int) ([]float32, bool) {
	if pix, err := readF16(base+".f16", n); err == nil {
		now := time.Now()
		os.Chtimes(base+".f16", now, now)
		return pix, true
	}
	raw, err := os.ReadFile(base + ".f32")
	if err != nil || len(raw) != 4*n {
		return nil, false
	}
	pix := make([]float32, n)
	for i := range pix {
		pix[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	if savePlane(base, pix) == nil {
		os.Remove(base + ".f32")
	}
	return pix, true
}

// readF16 decodes a .f16 file in 1 MB pieces, so reading a plane needs no
// copy of the whole file in memory.
func readF16(path string, n int) ([]float32, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() != int64(8+2*n) {
		return nil, errors.New("plane cache: wrong size")
	}
	var head [8]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || string(head[:4]) != planeMagic {
		return nil, errors.New("plane cache: not an RF16 file")
	}
	scale := math.Float32frombits(binary.LittleEndian.Uint32(head[4:]))
	pix := make([]float32, n)
	buf := make([]byte, 1<<20)
	for i := 0; i < n; {
		k := min(len(buf)/2, n-i)
		if _, err := io.ReadFull(f, buf[:2*k]); err != nil {
			return nil, err
		}
		for j := range k {
			pix[i+j] = half.To(binary.LittleEndian.Uint16(buf[2*j:])) * scale
		}
		i += k
	}
	return pix, nil
}

// hasPlane reports whether a plane is cached under base.
func hasPlane(base string) bool {
	for _, ext := range []string{".f16", ".f32"} {
		if _, err := os.Stat(base + ext); err == nil {
			return true
		}
	}
	return false
}

// trimCache removes the least recently used planes in dir (with their .json)
// until the planes there take at most limit bytes. Planes whose base name is
// in keep stay. It returns how many bytes it freed.
func trimCache(dir string, limit int64, keep map[string]bool) int64 {
	type plane struct {
		base string
		size int64
		used time.Time
	}
	var ps []plane
	var total int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, de := range entries {
		ext := filepath.Ext(de.Name())
		if ext != ".f16" && ext != ".f32" {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		base := strings.TrimSuffix(de.Name(), ext)
		if !keep[base] {
			ps = append(ps, plane{filepath.Join(dir, de.Name()), info.Size(), info.ModTime()})
		}
	}
	slices.SortFunc(ps, func(a, b plane) int { return a.used.Compare(b.used) })
	var freed int64
	for _, p := range ps {
		if total <= limit {
			break
		}
		if err := os.Remove(p.base); err != nil && !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		os.Remove(strings.TrimSuffix(p.base, filepath.Ext(p.base)) + ".json")
		total -= p.size
		freed += p.size
	}
	return freed
}
