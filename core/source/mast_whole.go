package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/umarbektokyo/roman/core/color"
)

// Whole-program mosaics. A program covers hundreds of sky cells (Orion: 572
// in its main projection region, 14 gigapixels), far too much to download
// while someone waits: at the server's 8 MB/s a cell takes about a minute.
// So the server builds each program once, in the background: it downloads
// every cell (the longest visit per filter, or a stack already on disk),
// cleans it like any cell, shrinks it K × K on a grid shared by the whole
// projection region and keeps only the shrunk planes, in
// <Root>/whole/<proposal>_k<K>/ (<cell>_<filter>.f16 and <cell>.json). The
// full-resolution download is dropped, so the cache of cells people open
// stays as it was. The region "all-<proposal>" joins what is built so far.
// Full resolution is one export away: the browser downloads the cells under
// a crop itself (core/fullres).

// wholePrefix starts the region ID of a whole-program mosaic.
const wholePrefix = "all-"

// WholeOrder is the order whole-program mosaics are built in: small programs
// first, so the first one is ready in about an hour, and the Galactic bulge
// (990 cells, about half of all the downloading) last.
var WholeOrder = []string{"roman-m13", "roman-hltds", "roman-gap", "roman-pfac", "roman-lmc", "roman-orion", "roman-bulge"}

// wholeMeta is <cell>.json in a whole-program directory.
type wholeMeta struct {
	cellGeom          // the shrunk planes
	Full     cellGeom `json:"full"`    // the cell at full resolution, as ReadCoadd gives it
	Filters  []string `json:"filters"` // filters this cell has
	// Offset was subtracted from each filter to match the cell's sky to the
	// cells built before it (see matchNeighbours).
	Offset map[string]float64 `json:"offset,omitempty"`
}

func (m *MAST) wholeDir(proposal string, k int) string {
	return filepath.Join(m.Root, "whole", fmt.Sprintf("%s_k%d", proposal, k))
}

// wholeSet is the cells of a program's whole mosaic: the listed ones (3+
// filters, near the middle) in its largest projection region, nearest the
// middle first, so the picture fills in from the centre.
func wholeSet(ix *mastIndex) []*mastCell {
	ra0, dec0 := ix.center()
	by := map[string][]*mastCell{}
	for _, c := range ix.Cells {
		if len(c.Filters) < minFilters || c.Sky == nil {
			continue
		}
		if ra, dec := cellCenter(c.Sky); angSep(ra, dec, ra0, dec0) > maxSpread {
			continue
		}
		by[c.ID[:6]] = append(by[c.ID[:6]], c)
	}
	var best []*mastCell
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range by {
			if !yield(k) {
				return
			}
		}
	}) {
		if len(by[k]) > len(best) {
			best = by[k]
		}
	}
	dist := func(c *mastCell) float64 { ra, dec := cellCenter(c.Sky); return angSep(ra, dec, ra0, dec0) }
	out := slices.Clone(best)
	slices.SortStableFunc(out, func(a, b *mastCell) int {
		da, db := dist(a), dist(b)
		switch {
		case da < db:
			return -1
		case da > db:
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// wholeK is how much each cell of a whole mosaic is shrunk: n cells of
// 5000 × 5000 px fit the size a joined picture aims for.
func wholeK(n int) int { return binFactor(max(n, 1), 5000*5000) }

// wholeCover is the share of cells that must have every filter of a whole
// mosaic. Filter coverage varies within a program (in M13 all 8 filters
// cover 58 of 120 cells), and a pixel missing one filter is a gap, so the
// mosaic keeps the most filters that nearly every cell has and leaves out
// the few cells that miss one (checked Dec 2026: 85 to 100 % of cells and
// 3 to 6 filters in each program).
const wholeCover = 0.9

// wholePick is a program's whole mosaic: its cells (see wholeSet) that have
// every one of its filters, and those filters by wavelength. Filters are
// taken most common first, each kept if wholeCover of the cells still have
// all kept so far (the first three are always kept).
func wholePick(ix *mastIndex) ([]*mastCell, []string) {
	cells := wholeSet(ix)
	n := map[string]int{}
	for _, c := range cells {
		for _, f := range c.Filters {
			n[f]++
		}
	}
	byCount := make([]string, 0, len(n))
	for f := range n {
		byCount = append(byCount, f)
	}
	slices.SortFunc(byCount, func(a, b string) int {
		if n[a] != n[b] {
			return n[b] - n[a]
		}
		return strings.Compare(a, b)
	})
	has := func(c *mastCell, fs []string) bool {
		for _, f := range fs {
			if _, ok := c.ByFilt[f]; !ok {
				return false
			}
		}
		return true
	}
	count := func(fs []string) int {
		k := 0
		for _, c := range cells {
			if has(c, fs) {
				k++
			}
		}
		return k
	}
	var chosen []string
	for _, f := range byCount {
		try := append(slices.Clone(chosen), f)
		if len(chosen) < minFilters || float64(count(try)) >= wholeCover*float64(len(cells)) {
			chosen = try
		}
	}
	var keep []*mastCell
	for _, c := range cells {
		if has(c, chosen) {
			keep = append(keep, c)
		}
	}
	slices.Sort(chosen)
	filters := make([]string, 0, len(chosen))
	for _, i := range color.Order(chosen) {
		filters = append(filters, chosen[i])
	}
	return keep, filters
}

// wholeBuilt counts the cells of a whole mosaic already on disk (cached;
// the builder keeps the count up to date).
func (m *MAST) wholeBuilt(proposal string, k int) int {
	m.wholeMu.Lock()
	defer m.wholeMu.Unlock()
	key := fmt.Sprintf("%s_k%d", proposal, k)
	if n, ok := m.wholeCount[key]; ok {
		return n
	}
	es, _ := os.ReadDir(m.wholeDir(proposal, k))
	n := 0
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".json") {
			n++
		}
	}
	if m.wholeCount == nil {
		m.wholeCount = map[string]int{}
	}
	m.wholeCount[key] = n
	return n
}

func (m *MAST) wholeAdd(proposal string, k int) {
	m.wholeBuilt(proposal, k) // fill the cache first
	m.wholeMu.Lock()
	m.wholeCount[fmt.Sprintf("%s_k%d", proposal, k)]++
	m.wholeMu.Unlock()
}

// wholeRegion lists a program's whole mosaic, once a cell of it is built.
func (m *MAST) wholeRegion(p mastProgram, ix *mastIndex) (Region, bool) {
	if !m.wholeOn(p.ID) {
		return Region{}, false
	}
	cells, filters := wholePick(ix)
	k := wholeK(len(cells))
	n := m.wholeBuilt(p.Proposal, k)
	if n == 0 {
		return Region{}, false
	}
	return Region{ID: wholePrefix + p.Proposal, Name: wholeName(n, len(cells)), Filters: filters,
		Box: [4]float64{0, 0, 1, 1}, Ready: true, Whole: true}, true
}

func wholeName(n, of int) string {
	if n >= of {
		return fmt.Sprintf("Whole program · %d cells", of)
	}
	return fmt.Sprintf("Whole program · %d of %d cells so far", n, of)
}

func (m *MAST) wholeOn(id string) bool {
	m.wholeMu.Lock()
	defer m.wholeMu.Unlock()
	return slices.Contains(m.wholeIDs, id)
}

// fetchWhole joins the built cells of a program's whole mosaic.
func (m *MAST) fetchWhole(prog mastProgram, ix *mastIndex, regionID string, p Progress) (*Frame, error) {
	if regionID != wholePrefix+prog.Proposal || !m.wholeOn(prog.ID) {
		return nil, ErrNotFound
	}
	cells, _ := wholePick(ix)
	return m.fetchWholeK(prog, ix, regionID, wholeK(len(cells)), p)
}

func (m *MAST) fetchWholeK(prog mastProgram, ix *mastIndex, regionID string, k int, p Progress) (*Frame, error) {
	cells, filters := wholePick(ix)
	dir := m.wholeDir(prog.Proposal, k)
	var frames []*Frame
	var ids []string
	for i, c := range cells {
		if i%20 == 0 {
			p(0.9*float64(i)/float64(len(cells)), fmt.Sprintf("reading cell %d of %d", i+1, len(cells)))
		}
		var wm wholeMeta
		mj, err := os.ReadFile(filepath.Join(dir, c.ID+".json"))
		if err != nil || json.Unmarshal(mj, &wm) != nil {
			continue
		}
		fr := &Frame{W: wm.W, H: wm.H, WCS: wm.WCS, Region: Region{ID: c.ID, Name: cellName(c.ID), Filters: filters}}
		ok := true
		for _, f := range filters {
			um, _ := color.Wavelength(f)
			ch := Channel{Filter: f, WavelengthUM: um, Unit: wm.Unit}
			if slices.Contains(wm.Filters, f) {
				if ch.Pix, ok = loadPlane(filepath.Join(dir, c.ID+"_"+strings.ToLower(f)), wm.W*wm.H); !ok {
					break
				}
			} else {
				ch.Pix = make([]float32, wm.W*wm.H)
				for j := range ch.Pix {
					ch.Pix[j] = float32(math.NaN())
				}
			}
			fr.Channels = append(fr.Channels, ch)
		}
		if ok && fr.WCS != nil {
			frames = append(frames, fr)
			ids = append(ids, c.ID)
		}
	}
	if len(frames) == 0 {
		return nil, errors.New("no cell of this program is built yet; it fills in by itself, check back in a few minutes")
	}
	p(0.92, "joining cells")
	out, err := Mosaic(frames)
	if err != nil {
		return nil, err
	}
	out.Dataset = m.dataset(prog, ix)
	out.Region = Region{ID: regionID, Name: wholeName(len(frames), len(cells)), Filters: filters,
		Width: out.W, Height: out.H, Box: [4]float64{0, 0, 1, 1}, Sky: Corners(out.WCS, out.W, out.H), Whole: true}
	out.Notes = []string{fmt.Sprintf("The whole program: %d sky cells, each shrunk %d × %d and joined (overlaps averaged). Export can download any part at full resolution, straight from NASA's archive to your computer.", len(frames), k, k)}
	if len(frames) < len(cells) {
		out.Notes = append(out.Notes, fmt.Sprintf("Still being built: %d of %d cells so far. More appear by themselves.", len(frames), len(cells)))
		out.Pending = true
	}
	out.FullRes = &FullRes{K: k, Regions: ids}
	p(1, "ready")
	return out, nil
}

// BuildWhole builds the whole-program mosaics of the given datasets, one
// after another, then keeps them up to date as MAST lists new cells. It
// steps aside whenever someone is downloading a cell (the cell it was on is
// tried again later), so it never slows down a picture someone waits for.
func (m *MAST) BuildWhole(ctx context.Context, ids []string) {
	m.wholeMu.Lock()
	m.wholeIDs = slices.Clone(ids)
	m.wholeMu.Unlock()
	for ctx.Err() == nil {
		for _, id := range ids {
			prog, ok := m.program(id)
			if !ok {
				continue
			}
			ix, err := m.load(ctx, prog.Proposal)
			if err != nil {
				log.Printf("mast whole %s: %v", id, err)
				continue
			}
			m.buildWhole(ctx, prog, ix)
			if ctx.Err() != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(indexTTL):
		}
	}
}

// wholeNotify is how often open whole-program pictures are told more cells
// are ready.
const wholeNotify = 5 * time.Minute

func (m *MAST) buildWhole(ctx context.Context, prog mastProgram, ix *mastIndex) {
	cells, filters := wholePick(ix)
	k := wholeK(len(cells))
	dir := m.wholeDir(prog.Proposal, k)
	var todo []*mastCell
	for _, c := range cells {
		if _, err := os.Stat(filepath.Join(dir, c.ID+".json")); err != nil {
			todo = append(todo, c)
		}
	}
	if len(todo) == 0 {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("mast whole %s: %v", prog.ID, err)
		return
	}
	log.Printf("mast whole %s: building %d of %d cells in %s, shrunk %d × %d", prog.ID, len(todo), len(cells), strings.Join(filters, " "), k, k)
	t0, told, built, failed := time.Now(), time.Now(), 0, 0
	notify := func() {
		if m.OnDeeper != nil {
			m.OnDeeper(wholePrefix + prog.Proposal)
		}
	}
	streak, tries := 0, 0 // failures in a row, and tries of this cell
	for i := 0; i < len(todo); {
		if err := m.waitIdle(ctx); err != nil {
			return
		}
		cctx, cancel := context.WithCancel(ctx)
		m.wholeMu.Lock()
		m.wholeStop = cancel
		m.wholeMu.Unlock()
		err := m.wholeCell(cctx, todo[i], filters, k, dir)
		m.wholeMu.Lock()
		m.wholeStop = nil
		m.wholeMu.Unlock()
		cancel()
		<-m.dl
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, context.Canceled):
			continue // someone started a download: this cell again, once it is done
		case err != nil:
			// The network may be down (seen: DNS gone for an hour, and 107 cells
			// "failed" in a minute). Wait longer after each failure in a row and
			// try the cell again; give up on one cell only after 3 tries.
			streak++
			tries++
			log.Printf("mast whole %s: %s (try %d): %v", prog.ID, todo[i].ID, tries, err)
			wait := min(wholeRetry<<min(streak-1, 6), 30*time.Minute)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if tries < 3 {
				continue
			}
			failed++
		default:
			streak = 0
			built++
			m.wholeAdd(prog.Proposal, k)
		}
		i, tries = i+1, 0
		if time.Since(told) > wholeNotify {
			told = time.Now()
			notify()
		}
	}
	log.Printf("mast whole %s: %d cells built, %d failed, %.0f min", prog.ID, built, failed, time.Since(t0).Minutes())
	notify()
}

// waitIdle waits until nobody is downloading a cell, then takes a download
// slot (the caller gives it back).
func (m *MAST) waitIdle(ctx context.Context) error {
	m.dlOnce.Do(func() { m.dl = make(chan struct{}, maxDownloads) })
	for {
		if m.userDL.Load() == 0 {
			select {
			case m.dl <- struct{}{}:
				if m.userDL.Load() == 0 {
					return nil
				}
				<-m.dl
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// userDownload marks a download someone waits for; the whole-program
// builder stops its current cell and waits until done is called.
func (m *MAST) userDownload() (done func()) {
	m.userDL.Add(1)
	m.wholeMu.Lock()
	if m.wholeStop != nil {
		m.wholeStop()
	}
	m.wholeMu.Unlock()
	return func() { m.userDL.Add(-1) }
}

// wholeCell downloads (or reads from the cache) the given filters of a cell,
// cleans it, shrinks it and keeps the shrunk planes.
func (m *MAST) wholeCell(ctx context.Context, c *mastCell, filters []string, k int, dir string) error {
	nf := len(filters)
	chans := make([]Channel, nf)
	geoms := make([]cellGeom, nf)
	errs := make([]error, nf)
	var wg sync.WaitGroup
	for i, f := range filters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if m.stacks(c, f) {
				if ch, sm, ok := m.loadStack(c, f); ok {
					chans[i], geoms[i] = ch, sm.cellGeom
					return
				}
			}
			chans[i], geoms[i], errs[i] = m.plane(ctx, c.ByFilt[f].ObsID+"_coadd.asdf", func(float64, string) {}, false)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		if ctx.Err() != nil {
			return context.Canceled
		}
		return err
	}
	g := geoms[0]
	fr := &Frame{W: g.W, H: g.H, WCS: g.WCS}
	for i, f := range filters {
		if geoms[i].W != g.W || geoms[i].H != g.H {
			return fmt.Errorf("%s is %d×%d, %s %d×%d", f, geoms[i].W, geoms[i].H, filters[0], g.W, g.H)
		}
		ch := chans[i]
		ch.Filter = f
		fr.Channels = append(fr.Channels, ch)
	}
	if g.WCS == nil {
		return errors.New("no WCS")
	}
	CleanCell(fr)
	b := Bin(fr, k, -int(math.Round(g.WCS.CRPix[0])), -int(math.Round(g.WCS.CRPix[1])))
	off := m.matchNeighbours(c, b, dir)
	for _, ch := range b.Channels {
		if o := off[ch.Filter]; o != 0 {
			for i := range ch.Pix {
				ch.Pix[i] -= float32(o)
			}
		}
	}
	for _, ch := range b.Channels {
		if err := savePlane(filepath.Join(dir, c.ID+"_"+strings.ToLower(ch.Filter)), ch.Pix); err != nil {
			return err
		}
	}
	wm := wholeMeta{cellGeom: cellGeom{W: b.W, H: b.H, WCS: b.WCS, Unit: g.Unit}, Full: g, Filters: filters, Offset: off}
	mj, _ := json.Marshal(wm)
	return writeAtomic(filepath.Join(dir, c.ID+".json"), mj) // written last: marks the cell done
}

// wholeRetry is the first wait after a failed cell; it doubles with each
// failure in a row, up to 30 minutes.
var wholeRetry = 30 * time.Second

// matchNeighbours measures, per filter, how much brighter a shrunk cell's
// sky is than the cells next to it that are already built: the median
// difference over their overlap (sky cells overlap by a few hundred pixels).
// Cells come from different visits with their own sky levels, and joined as
// they are they make a patchwork (seen in M13, Dec 2026). The builder goes
// from the middle outwards, so every cell but the first has a built
// neighbour, and the whole mosaic follows the first cell's sky.
func (m *MAST) matchNeighbours(c *mastCell, b *Frame, dir string) map[string]float64 {
	cx, cy, ok := cellXY(c.ID)
	if !ok || b.WCS == nil {
		return nil
	}
	diffs := map[string][]float32{}
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if dx == 0 && dy == 0 {
				continue
			}
			id := fmt.Sprintf("%sx%dy%d", c.ID[:6], cx+dx, cy+dy)
			var nm wholeMeta
			mj, err := os.ReadFile(filepath.Join(dir, id+".json"))
			if err != nil || json.Unmarshal(mj, &nm) != nil || nm.WCS == nil {
				continue
			}
			// neighbour pixel (x, y) is pixel (x + ox, y + oy) of this cell
			ox := int(math.Round(b.WCS.CRPix[0] - nm.WCS.CRPix[0]))
			oy := int(math.Round(b.WCS.CRPix[1] - nm.WCS.CRPix[1]))
			for _, ch := range b.Channels {
				if !slices.Contains(nm.Filters, ch.Filter) {
					continue
				}
				np, ok := loadPlane(filepath.Join(dir, id+"_"+strings.ToLower(ch.Filter)), nm.W*nm.H)
				if !ok {
					continue
				}
				for y := max(0, -oy); y < min(nm.H, b.H-oy); y++ {
					for x := max(0, -ox); x < min(nm.W, b.W-ox); x++ {
						v, u := ch.Pix[(y+oy)*b.W+x+ox], np[y*nm.W+x]
						if v == v && u == u {
							diffs[ch.Filter] = append(diffs[ch.Filter], v-u)
						}
					}
				}
			}
		}
	}
	out := map[string]float64{}
	for f, d := range diffs {
		if len(d) >= 100 {
			slices.Sort(d)
			out[f] = float64(d[len(d)/2])
		}
	}
	return out
}

// cellXY reads the grid position out of a cell ID ("249p38x29y63" → 29, 63).
func cellXY(id string) (x, y int, ok bool) {
	if len(id) < 7 {
		return 0, 0, false
	}
	_, err := fmt.Sscanf(id[6:], "x%dy%d", &x, &y)
	return x, y, err == nil
}

// FullResCells describes cells of a program for the browser's
// full-resolution export: placement at full resolution, and the public URL
// and size of each filter's longest visit.
func (m *MAST) FullResCells(ctx context.Context, id string, regions, filters []string) ([]FullResCell, error) {
	prog, ok := m.program(id)
	if !ok {
		return nil, ErrNotFound
	}
	ix, err := m.load(ctx, prog.Proposal)
	if err != nil {
		return nil, err
	}
	cells, _ := wholePick(ix)
	return m.fullResCells(ctx, ix, m.wholeDir(prog.Proposal, wholeK(len(cells))), regions, filters)
}

func (m *MAST) fullResCells(ctx context.Context, ix *mastIndex, whole string, regions, filters []string) ([]FullResCell, error) {
	out := make([]FullResCell, 0, len(regions))
	type job struct {
		cell    int
		filter  string
		product string
	}
	var jobs []job
	for _, r := range regions {
		c := ix.byID[r]
		if c == nil {
			return nil, fmt.Errorf("cell %s: %w", r, ErrNotFound)
		}
		g, ok := m.fullGeom(c, whole)
		if !ok {
			return nil, fmt.Errorf("cell %s is not on this server any more; open it again", r)
		}
		out = append(out, FullResCell{ID: c.ID, W: g.W, H: g.H, CRPix: g.WCS.CRPix, Files: map[string]RemoteRef{}, Offset: m.wholeOffset(c, whole)})
		for _, f := range filters {
			if o, ok := c.ByFilt[f]; ok {
				jobs = append(jobs, job{len(out) - 1, f, o.ObsID + "_coadd.asdf"})
			}
		}
	}
	refs := make([]RemoteRef, len(jobs))
	errs := make([]error, len(jobs))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			refs[i], errs[i] = m.remoteRef(ctx, j.product)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	for i, j := range jobs {
		out[j.cell].Files[j.filter] = refs[i]
	}
	return out, nil
}

// fullGeom is a cell's full-resolution placement, from whatever of it is on
// disk: its whole-program entry, a stack or its longest visits.
func (m *MAST) fullGeom(c *mastCell, wholeDir string) (cellGeom, bool) {
	var wm wholeMeta
	if mj, err := os.ReadFile(filepath.Join(wholeDir, c.ID+".json")); err == nil && json.Unmarshal(mj, &wm) == nil && wm.Full.WCS != nil {
		return wm.Full, true
	}
	for _, f := range c.Filters {
		for _, base := range []string{m.stackBase(c, f), m.visitBase(c.ByFilt[f])} {
			var g cellGeom
			if mj, err := os.ReadFile(base + ".json"); err == nil && json.Unmarshal(mj, &g) == nil && g.WCS != nil {
				return g, true
			}
		}
	}
	return cellGeom{}, false
}

// wholeOffset is the sky offset a cell got in its whole-program mosaic, if any.
func (m *MAST) wholeOffset(c *mastCell, wholeDir string) map[string]float64 {
	var wm wholeMeta
	if mj, err := os.ReadFile(filepath.Join(wholeDir, c.ID+".json")); err == nil && json.Unmarshal(mj, &wm) == nil {
		return wm.Offset
	}
	return nil
}

// remoteRef resolves a product to its public URL and size (cached).
func (m *MAST) remoteRef(ctx context.Context, product string) (RemoteRef, error) {
	if r, ok := m.refs.Load(product); ok {
		return r.(RemoteRef), nil
	}
	rf, err := m.OpenRemote(ctx, product)
	if err != nil {
		return RemoteRef{}, fmt.Errorf("%s: %w", product, err)
	}
	// MAST's links spell out ":443", which a page cannot send as the host
	r := RemoteRef{URL: strings.Replace(rf.url, ".amazonaws.com:443/", ".amazonaws.com/", 1), Size: rf.Size}
	m.refs.Store(product, r)
	return r, nil
}
