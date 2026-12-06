package source

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeCube is a FITS file shaped like an OpenUniverse coadd: n×n×layers
// float32, layer 0 = value(filterIndex, x, yFile).
func fakeCube(n, layers, fi int) []byte {
	var h strings.Builder
	for _, c := range []string{"SIMPLE  =                    T", "BITPIX  =                  -32", "NAXIS   =                    4",
		fmt.Sprintf("NAXIS1  = %20d", n), fmt.Sprintf("NAXIS2  = %20d", n), fmt.Sprintf("NAXIS3  = %20d", layers), "NAXIS4  =                    1",
		"CRPIX1  =              15424.5", "CRPIX2  =              15424.5", "CDELT1  = -1.0850694444444E-05", "CDELT2  =  1.0850694444444E-05",
		"CTYPE1  = 'RA---STG'", "CTYPE2  = 'DEC--STG'", "CRVAL1  =                 9.55", "CRVAL2  =                -44.1", "LONPOLE =                180.0", "END"} {
		fmt.Fprintf(&h, "%-80s", c)
	}
	for h.Len()%2880 != 0 {
		h.WriteByte(' ')
	}
	var b bytes.Buffer
	b.WriteString(h.String())
	for l := range layers {
		for y := range n {
			for x := range n {
				v := float32(fi*1000 + y*10 + x)
				if l > 0 {
					v = -1
				}
				binary.Write(&b, binary.BigEndian, v)
			}
		}
	}
	return b.Bytes()
}

func TestOpenUniverse(t *testing.T) {
	const n = 8
	var hits atomic.Int32
	files := map[string][]byte{}
	for i, f := range ouFilters {
		files[fmt.Sprintf("/%s/Row20/prod_%c_13_20_map.fits", f[0], f[0][0])] = fakeCube(n, 3, i)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "x.fits", time.Time{}, bytes.NewReader(b))
	}))
	defer ts.Close()
	o := &OpenUniverse{Root: t.TempDir(), Base: ts.URL, N: n}
	ctx := context.Background()

	regs, _ := o.ListRegions(ctx, ouID)
	if len(regs) != 144 || regs[0].ID != "c12-r23" || regs[0].Box[1] != 0 {
		t.Fatalf("regions: %d first %+v", len(regs), regs[0])
	}
	var last float64
	fr, err := o.Fetch(ctx, ouID, "c13-r20", func(f float64, _ string) {
		if f < last-1e-9 {
			t.Errorf("progress went back %f -> %f", last, f)
		}
		last = f
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fr.Channels) != 5 || fr.Channels[2].Filter != "F158" || math.Abs(fr.Channels[2].WavelengthUM-1.577) > 1e-9 || !fr.Dataset.Synthetic {
		t.Fatalf("channels %+v", fr.Channels[2])
	}
	// row 0 of the frame is the top of the sky = the last row in the file
	if got := fr.Channels[1].Pix[0*n+3]; got != float32(1*1000+(n-1)*10+3) {
		t.Errorf("flip: got %g", got)
	}
	// the top-left pixel is north of the bottom-left one
	_, dTop := fr.WCS.PixToWorld(0, 0)
	_, dBot := fr.WCS.PixToWorld(0, n-1)
	if !(dTop > dBot) || fr.WCS.Proj != "STG" {
		t.Errorf("north not up: %f %f %+v", dTop, dBot, fr.WCS)
	}
	before := hits.Load()
	fr2, err := o.Fetch(ctx, ouID, "c13-r20", nil)
	if err != nil || hits.Load() != before {
		t.Fatalf("second fetch hit the network (%d→%d) err=%v", before, hits.Load(), err)
	}
	if math.Abs(float64(fr2.Channels[4].Pix[5]-fr.Channels[4].Pix[5])) > 0 || fr2.WCS.CRPix != fr.WCS.CRPix {
		t.Error("cache differs from download")
	}
	for _, bad := range []string{"c11-r20", "c13-r24", "../x", "c13r20", "c1e1-r20"} {
		if _, err := o.Fetch(ctx, ouID, bad, nil); err != ErrNotFound {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := o.Fetch(ctx, ouID, "c14-r20", nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing file: %v", err)
	}
}

func TestOUBlockOutline(t *testing.T) {
	// block (12,12)'s centre must land on IRSA's published centre
	ra, dec := ouBlockWCS(12, 12).PixToWorld(1343.5, 1343.5)
	if math.Abs(ra-9.76330352) > 2e-4 || math.Abs(dec+44.2525849) > 2e-4 {
		t.Errorf("centre %.5f %.5f", ra, dec)
	}
	regs, _ := (&OpenUniverse{}).ListRegions(context.Background(), ouID)
	if len(regs) != 144 || len(regs[0].Sky) != 4 {
		t.Fatal(len(regs))
	}
}
