package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/umarbektokyo/roman/core/color"
)

// MAST lists and fetches real Roman WFI level-3 sky-cell coadds from the
// Mikulski Archive for Space Telescopes. Searching is anonymous; downloading
// works anonymously for public data; a MAST token is only needed for
// proprietary data. See docs/DATA_NOTES.md.
type MAST struct {
	Root   string       // cache: <Root>/<proposal>.json indexes, <Root>/cells/... pixels
	Client *http.Client // nil = http.DefaultClient
	Token  func() string
	API    string // default https://mast.stsci.edu
	// CacheBytes caps the downloaded planes kept in <Root>/cells; the least
	// recently opened go first. 0 keeps everything.
	CacheBytes int64
	// MaxVisits is how many visits per filter are stacked (1–8, default 4).
	MaxVisits int
	// OnDeeper is called with a cell's ID when the background stacking of
	// its visits has finished, so frames made from single visits can be
	// let go and reopened deeper.
	OnDeeper func(cellID string)

	mu         sync.Mutex
	index      map[string]*mastIndex // by proposal
	refreshing map[string]bool       // proposals being re-asked in the background

	// Downloads are limited (each cell is 0.5 to 0.8 GB in memory while it
	// arrives); cells already on disk never wait behind them.
	dlOnce    sync.Once
	dl        chan struct{}
	fileMu    sync.Map // product name → *sync.Mutex: one download per file
	upgrading sync.Map // cell ID → true while its stacks are built in the background

	// whole-program mosaics (mast_whole.go)
	wholeMu    sync.Mutex
	wholeIDs   []string           // datasets being built
	wholeCount map[string]int     // cells built, by directory
	wholeStop  context.CancelFunc // stops the cell being built
	userDL     atomic.Int64       // downloads someone is waiting for
	refs       sync.Map           // product → RemoteRef
}

// trim keeps the plane cache under CacheBytes, never removing cell c.
func (m *MAST) trim(c *mastCell) {
	keep := map[string]bool{}
	for _, f := range c.Filters {
		keep[filepath.Base(m.stackBase(c, f))] = true
		for _, o := range c.Visits[f] {
			keep[o.ObsID+"_coadd"] = true
		}
	}
	if n := trimCache(filepath.Join(m.Root, "cells"), m.CacheBytes, keep); n > 0 {
		log.Printf("mast cache: removed %.0f MB of least recently used cells (limit %.0f GB)", float64(n)/1e6, float64(m.CacheBytes)/1e9)
	}
}

// maxDownloads is how many cells may download from MAST at the same time.
const maxDownloads = 2

// mastProgram is one curated commissioning program. Titles say what is in
// the picture; the official title is kept in the description.
type mastProgram struct {
	ID, Proposal, Title, Description string
}

var mastPrograms = []mastProgram{
	{"roman-orion", "1083", "Orion Nebula",
		"The Orion Nebula and the Trapezium cluster, the nearest big star nursery, about 1,350 light-years away. Roman commissioning program 1083 (CAR-916.5)."},
	{"roman-lmc", "1006", "Large Magellanic Cloud",
		"A crowded field in the Large Magellanic Cloud, a small galaxy orbiting the Milky Way, used to check WFI photometry and astrometry. Program 1006 (CAR-138), all eight imaging filters."},
	{"roman-bulge", "1054", "Galactic bulge",
		"Toward the centre of the Milky Way, where Roman's Galactic Bulge Time Domain Survey will look for planets. Program 1054 (CAR-910, early GBTDS)."},
	{"roman-m13", "1055", "Hercules globular cluster (M13)",
		"Around M13, a ball of several hundred thousand old stars about 22,000 light-years away. Program 1055 (CAR-912, a second crowded field)."},
	{"roman-hltds", "1062", "Deep field, Horologium",
		"A field far from the Milky Way's plane, full of distant galaxies, observed to try the High Latitude Time Domain Survey strategy. Program 1062 (CAR-915)."},
	{"roman-pfac", "1084", "Deep field near the north ecliptic pole",
		"A deep extragalactic field used for the PFAC deep-field checkout. Program 1084 (CAR-917)."},
	{"roman-gap", "1089", "Southern galaxies field",
		"Galaxies observed to fill gaps in the commissioning schedule. Program 1089 (CAR-922)."},
}

const mastCredit = "NASA, STScI. Nancy Grace Roman Space Telescope commissioning data from MAST (public, no proprietary period)."

type mastObs struct {
	ObsID    string  `json:"obs_id"`
	Title    string  `json:"obs_title"`
	Filter   string  `json:"filters"`
	TMin     float64 `json:"t_min"` // MJD
	ExpTime  float64 `json:"t_exptime"`
	SRegion  string  `json:"s_region"`
	CalLevel int     `json:"calib_level"`
}

type mastCell struct {
	ID      string
	Sky     [][2]float64
	ByFilt  map[string]mastObs   // longest exposure per filter
	Visits  map[string][]mastObs // every visit per filter, longest exposure first
	Newest  float64
	Filters []string // wavelength order
}

type mastIndex struct {
	Fetched time.Time
	Cells   []*mastCell
	byID    map[string]*mastCell
	Newest  float64
}

// cellRE splits a level-3 product name into the sky cell and the filter.
var cellRE = regexp.MustCompile(`^r\d+_p_v\d+_([0-9]{3}[mp][0-9]{2}x\d+y\d+)_(f\d{3})$`)

func (m *MAST) api() string {
	if m.API != "" {
		return strings.TrimRight(m.API, "/")
	}
	return "https://mast.stsci.edu"
}

func (m *MAST) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return http.DefaultClient
}

func (m *MAST) program(id string) (mastProgram, bool) {
	for _, p := range mastPrograms {
		if p.ID == id {
			return p, true
		}
	}
	return mastProgram{}, false
}

// load returns a program's cell index: memory, then disk (if younger than
// 6 hours), then MAST. A stale disk copy is used if MAST can't be reached.
// indexTTL is how long a program's file list counts as fresh.
const indexTTL = 6 * time.Hour

// load returns a program's file list. A stale list is still returned at once
// and refreshed in the background: asking MAST takes up to a minute, and
// nobody should stare at an empty picker for that. Only a program never seen
// before waits for MAST.
func (m *MAST) load(ctx context.Context, proposal string) (*mastIndex, error) {
	m.mu.Lock()
	if m.index == nil {
		m.index = map[string]*mastIndex{}
	}
	ix := m.index[proposal]
	m.mu.Unlock()
	if ix == nil {
		path := filepath.Join(m.Root, proposal+".json")
		if raw, err := os.ReadFile(path); err == nil {
			if p, err := parseMASTIndex(raw); err == nil {
				if fi, e := os.Stat(path); e == nil {
					p.Fetched = fi.ModTime()
				}
				ix = p
				m.mu.Lock()
				m.index[proposal] = ix
				m.mu.Unlock()
			}
		}
	}
	if ix == nil {
		return m.refresh(ctx, proposal)
	}
	if time.Since(ix.Fetched) > indexTTL {
		m.mu.Lock()
		if m.refreshing == nil {
			m.refreshing = map[string]bool{}
		}
		busy := m.refreshing[proposal]
		m.refreshing[proposal] = true
		m.mu.Unlock()
		if !busy {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				defer cancel()
				if _, err := m.refresh(ctx, proposal); err != nil {
					log.Printf("mast: refreshing %s: %v (keeping the old list)", proposal, err)
				}
				m.mu.Lock()
				delete(m.refreshing, proposal)
				m.mu.Unlock()
			}()
		}
	}
	return ix, nil
}

// refresh asks MAST for a program's files now and caches the answer.
func (m *MAST) refresh(ctx context.Context, proposal string) (*mastIndex, error) {
	raw, err := m.query(ctx, proposal)
	if err != nil {
		return nil, err
	}
	ix, err := parseMASTIndex(raw)
	if err != nil {
		return nil, err
	}
	ix.Fetched = time.Now()
	os.MkdirAll(m.Root, 0o755)
	writeAtomic(filepath.Join(m.Root, proposal+".json"), raw)
	m.mu.Lock()
	m.index[proposal] = ix
	m.mu.Unlock()
	return ix, nil
}

// query asks MAST's CAOM service for every observation of a proposal.
func (m *MAST) query(ctx context.Context, proposal string) ([]byte, error) {
	req := map[string]any{
		"service": "Mast.Caom.Filtered", "format": "json", "pagesize": 200000,
		"params": map[string]any{
			"columns": "obs_id,obs_title,filters,t_min,t_exptime,s_region,calib_level",
			"filters": []map[string]any{
				{"paramName": "obs_collection", "values": []string{"ROMAN"}},
				{"paramName": "proposal_id", "values": []string{proposal}},
			},
		},
	}
	b, _ := json.Marshal(req)
	r, err := http.NewRequestWithContext(ctx, "POST", m.api()+"/api/v0/invoke", strings.NewReader("request="+url.QueryEscape(string(b))))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("User-Agent", "roman-photo/1")
	resp, err := m.client().Do(r)
	if err != nil {
		return nil, fmt.Errorf("MAST search: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("MAST search: HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func parseMASTIndex(raw []byte) (*mastIndex, error) {
	var resp struct {
		Status string    `json:"status"`
		Data   []mastObs `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("MAST response: %w", err)
	}
	if resp.Status != "COMPLETE" {
		return nil, fmt.Errorf("MAST response status %q", resp.Status)
	}
	ix := &mastIndex{byID: map[string]*mastCell{}}
	for _, o := range resp.Data {
		if o.CalLevel != 3 {
			continue
		}
		mm := cellRE.FindStringSubmatch(o.ObsID)
		if mm == nil {
			continue
		}
		c := ix.byID[mm[1]]
		if c == nil {
			c = &mastCell{ID: mm[1], ByFilt: map[string]mastObs{}, Visits: map[string][]mastObs{}}
			ix.byID[mm[1]] = c
			ix.Cells = append(ix.Cells, c)
		}
		f := strings.ToUpper(mm[2])
		c.Visits[f] = append(c.Visits[f], o)
		if c.Sky == nil {
			c.Sky = parsePolygon(o.SRegion)
		}
		c.Newest = math.Max(c.Newest, o.TMin)
		ix.Newest = math.Max(ix.Newest, o.TMin)
	}
	for _, c := range ix.Cells {
		names := make([]string, 0, len(c.Visits))
		for f, vs := range c.Visits {
			// longest first; equal exposures keep MAST's order, so the
			// longest visit is the one earlier versions chose and cached
			sort.SliceStable(vs, func(i, j int) bool { return vs[i].ExpTime > vs[j].ExpTime })
			c.ByFilt[f] = vs[0]
			names = append(names, f)
		}
		order := color.Order(names)
		for _, k := range order {
			c.Filters = append(c.Filters, names[k])
		}
	}
	sort.Slice(ix.Cells, func(i, j int) bool { return ix.Cells[i].ID < ix.Cells[j].ID })
	return ix, nil
}

// parsePolygon reads "POLYGON [ICRS] ra dec ra dec ..." into corners.
func parsePolygon(s string) [][2]float64 {
	f := strings.Fields(s)
	var nums []float64
	for _, t := range f {
		if v, err := strconv.ParseFloat(t, 64); err == nil {
			nums = append(nums, v)
		}
	}
	if len(f) == 0 || !strings.EqualFold(f[0], "POLYGON") || len(nums) < 6 || len(nums)%2 != 0 {
		return nil
	}
	out := make([][2]float64, 0, len(nums)/2)
	for i := 0; i < len(nums); i += 2 {
		out = append(out, [2]float64{nums[i], nums[i+1]})
	}
	return out
}

// mjdDate formats a modified Julian date as YYYY-MM-DD (UTC).
func mjdDate(mjd float64) string {
	if mjd <= 0 {
		return ""
	}
	t := time.Date(1858, 11, 17, 0, 0, 0, 0, time.UTC).Add(time.Duration(mjd * 24 * float64(time.Hour)))
	return t.Format("2006-01-02")
}

func (m *MAST) dataset(p mastProgram, ix *mastIndex) Dataset {
	d := Dataset{ID: p.ID, Title: p.Title, Description: p.Description, Credit: mastCredit, Kind: "roman"}
	if ix != nil {
		d.Date = mjdDate(ix.Newest)
	}
	return d
}

func (m *MAST) ListDatasets(ctx context.Context) ([]Dataset, error) {
	out := make([]Dataset, len(mastPrograms))
	errs := make([]error, len(mastPrograms))
	var wg sync.WaitGroup
	for i, p := range mastPrograms {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ix, err := m.load(ctx, p.Proposal)
			errs[i] = err
			out[i] = m.dataset(p, ix)
		}()
	}
	wg.Wait()
	keep := []Dataset{}
	for i, d := range out {
		if errs[i] == nil {
			keep = append(keep, d)
		}
	}
	if len(keep) == 0 {
		return keep, errors.Join(errs...)
	}
	return keep, nil
}

// minFilters is how many filters a cell needs to make a color picture.
const minFilters = 3

func (m *MAST) ListRegions(ctx context.Context, id string) ([]Region, error) {
	p, ok := m.program(id)
	if !ok {
		return nil, ErrNotFound
	}
	ix, err := m.load(ctx, p.Proposal)
	if err != nil {
		return nil, err
	}
	out := []Region{}
	ra0, dec0 := ix.center()
	for _, c := range ix.Cells {
		if len(c.Filters) < minFilters || c.Sky == nil {
			continue
		}
		if ra, dec := cellCenter(c.Sky); angSep(ra, dec, ra0, dec0) > maxSpread {
			continue // a stray cell far from the target (seen in program 1083) would zoom the map out to nothing
		}
		out = append(out, Region{ID: c.ID, Name: cellName(c.ID), Filters: c.Filters, Sky: c.Sky,
			Box: [4]float64{0, 0, 1, 1}, Bytes: m.downloadBytes(c), Ready: m.cached(c)})
	}
	if r, ok := m.wholeRegion(p, ix); ok {
		out = append(out, r)
	}
	return out, nil
}

// downloadBytes is a rough size of what opening c downloads: about 100 MB a
// visit file (less where a visit covers little of the cell).
func (m *MAST) downloadBytes(c *mastCell) int64 {
	var n int64
	for _, f := range c.Filters {
		n += int64(len(m.visits(c, f)))
	}
	return n * 100 << 20
}

// maxSpread is how far (degrees) a cell may sit from the middle of its
// program and still be listed.
const maxSpread = 8.0

func cellCenter(sky [][2]float64) (ra, dec float64) {
	var x, y, z float64
	for _, p := range sky {
		r, d := p[0]*math.Pi/180, p[1]*math.Pi/180
		x, y, z = x+math.Cos(d)*math.Cos(r), y+math.Cos(d)*math.Sin(r), z+math.Sin(d)
	}
	return math.Mod(math.Atan2(y, x)*180/math.Pi+360, 360), math.Atan2(z, math.Hypot(x, y)) * 180 / math.Pi
}

func angSep(ra1, dec1, ra2, dec2 float64) float64 {
	r := math.Pi / 180
	c := math.Sin(dec1*r)*math.Sin(dec2*r) + math.Cos(dec1*r)*math.Cos(dec2*r)*math.Cos((ra1-ra2)*r)
	return math.Acos(math.Max(-1, math.Min(1, c))) / r
}

// center is the median position of the program's cells: robust to strays.
func (ix *mastIndex) center() (ra, dec float64) {
	var ras, decs []float64
	for _, c := range ix.Cells {
		if c.Sky != nil {
			r, d := cellCenter(c.Sky)
			ras, decs = append(ras, r), append(decs, d)
		}
	}
	if len(ras) == 0 {
		return 0, 0
	}
	slices.Sort(ras)
	slices.Sort(decs)
	return ras[len(ras)/2], decs[len(decs)/2]
}

// cached reports whether every filter of a cell is in the local cache, as a
// stack or as its longest visit: the cell opens without downloading.
func (m *MAST) cached(c *mastCell) bool {
	for _, f := range c.Filters {
		if !hasPlane(m.stackBase(c, f)) && !hasPlane(m.visitBase(c.ByFilt[f])) {
			return false
		}
	}
	return true
}

// cellName turns "083m06x23y45" into "cell 23·45 (083−06)".
func cellName(id string) string {
	i := strings.IndexByte(id, 'x')
	j := strings.IndexByte(id, 'y')
	if i < 0 || j < i {
		return id
	}
	return fmt.Sprintf("cell %s·%s", id[i+1:j], id[j+1:])
}

// ErrNeedToken means downloads need a MAST token and none is set.
var ErrNeedToken = errors.New("MAST asked for a token for this file (free: https://auth.mast.stsci.edu/token); set MAST_TOKEN")

func (m *MAST) token() string {
	if m.Token == nil {
		return ""
	}
	return m.Token()
}

// Fetch loads one sky cell, every filter. The file layout it reads is
// documented in docs/DATA_NOTES.md from real files.
func (m *MAST) Fetch(ctx context.Context, id, regionID string, p Progress) (*Frame, error) {
	if p == nil {
		p = func(float64, string) {}
	}
	prog, ok := m.program(id)
	if !ok {
		return nil, ErrNotFound
	}
	ix, err := m.load(ctx, prog.Proposal)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(regionID, wholePrefix) {
		return m.fetchWhole(prog, ix, regionID, p)
	}
	c := ix.byID[regionID]
	if c == nil || len(c.Filters) < minFilters {
		return nil, ErrNotFound
	}
	// Only the longest visit per filter is downloaded before the picture
	// opens; the other visits are stacked in the background (upgrade).
	if !m.cached(c) {
		if m.CacheBytes > 0 {
			defer m.trim(c) // after the download, keeping this cell
		}
		defer m.userDownload()() // the whole-program builder steps aside
		m.dlOnce.Do(func() { m.dl = make(chan struct{}, maxDownloads) })
		select {
		case m.dl <- struct{}{}:
		default:
			p(0, "waiting for another download to finish")
			select {
			case m.dl <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		defer func() { <-m.dl }()
	}
	fr := &Frame{Dataset: m.dataset(prog, ix),
		Region: Region{ID: c.ID, Name: cellName(c.ID), Filters: c.Filters, Sky: c.Sky, Box: [4]float64{0, 0, 1, 1}}}
	// all filters download at once: the wait is one file, not five in a row
	nf := len(c.Filters)
	chans := make([]Channel, nf)
	geoms := make([]cellGeom, nf)
	used := make([]int, nf) // visits in each filter's plane
	errs := make([]error, nf)
	done := make([]float64, nf)
	mb := make([]float64, nf)
	var pmu sync.Mutex
	report := func(i int, f float64, stage string) {
		pmu.Lock()
		defer pmu.Unlock()
		done[i] = f
		sum := 0.0
		for _, d := range done {
			sum += d
		}
		var got float64
		if _, err := fmt.Sscanf(stage, "downloading · %f MB", &got); err == nil {
			mb[i] = got
			all := 0.0
			for _, v := range mb {
				all += v
			}
			stage = fmt.Sprintf("downloading %d filters at once · %.0f MB", nf, all)
		}
		p(sum/float64(nf), stage)
	}
	var wg sync.WaitGroup
	for i, f := range c.Filters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			chans[i], geoms[i], used[i], errs[i] = m.filterPlane(ctx, c, f, func(fr float64, s string) { report(i, fr, s) })
		}()
	}
	wg.Wait()
	for i, f := range c.Filters {
		if errs[i] != nil {
			return nil, fmt.Errorf("%s: %w", f, errs[i])
		}
		ch, w := chans[i], geoms[i]
		um, _ := color.Wavelength(f)
		ch.Filter, ch.WavelengthUM = f, um
		if fr.W == 0 {
			fr.W, fr.H, fr.WCS = w.W, w.H, w.WCS
		} else if w.W != fr.W || w.H != fr.H {
			return nil, fmt.Errorf("%s is %d×%d, other filters %d×%d", f, w.W, w.H, fr.W, fr.H)
		}
		fr.Channels = append(fr.Channels, ch)
	}
	fr.Region.Width, fr.Region.Height = fr.W, fr.H
	CleanCell(fr)
	if !CropToData(fr) {
		return nil, fmt.Errorf("sky cell %s has no data in these filters", c.ID)
	}
	fr.Notes = append(fr.Notes, stackNote(c.Filters, used))
	if !m.complete(c) {
		fr.Notes = append(fr.Notes, "More visits of this cell are being downloaded and stacked now. The picture gets deeper and less noisy by itself when they are ready.")
		fr.Pending = true
		m.upgrade(c)
	}
	p(1, "ready")
	return fr, nil
}

// productURL resolves a product name to a short-lived download URL.
func (m *MAST) productURL(ctx context.Context, name string) (string, error) {
	tok := m.token() // optional: public data downloads anonymously (seen Dec 2026)
	req, err := http.NewRequestWithContext(ctx, "GET", m.api()+"/search/roman/api/v0.1/retrieve_product?product_name="+url.QueryEscape(name), nil)
	if err != nil {
		return "", err
	}
	if tok != "" {
		req.Header.Set("Authorization", "token "+tok)
	}
	req.Header.Set("User-Agent", "roman-photo/1")
	cl := *m.client()
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	switch {
	case (resp.StatusCode == 401 || resp.StatusCode == 403) && tok == "":
		return "", ErrNeedToken
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return "", fmt.Errorf("MAST refused the token (HTTP %d); it may have expired", resp.StatusCode)
	case resp.StatusCode/100 == 3 && resp.Header.Get("Location") != "":
		return resp.Header.Get("Location"), nil
	case resp.StatusCode == 200:
		return req.URL.String(), nil
	}
	return "", fmt.Errorf("MAST product %s: HTTP %d", name, resp.StatusCode)
}

// RemoteFile is an io.ReaderAt over HTTP range requests, with a page cache,
// that re-resolves its signed URL when it expires.
type RemoteFile struct {
	Size    int64
	resolve func() (string, error)
	client  *http.Client
	url     string
	pages   map[int64][]byte
	Fetched int64 // bytes downloaded
	OnRead  func(fetched int64)
	mu      sync.Mutex // url, Fetched and OnRead, for parallel range reads
}

// Big reads are split into chunks fetched side by side: one stream from
// the archive's S3 runs at a few MB/s, several run at several times that,
// and progress moves chunk by chunk instead of once at the end.
const (
	remoteChunk    = 8 << 20
	remoteParallel = 6
)

const remotePage = 1 << 20

// NewRemoteFile reads a file at a fixed URL whose size is known. The
// browser's full-resolution export uses it: MAST's public S3 bucket allows
// range reads from any page, but does not let a page read Content-Range, so
// the server passes the size along.
func NewRemoteFile(url string, size int64, client *http.Client) *RemoteFile {
	if client == nil {
		client = http.DefaultClient
	}
	return &RemoteFile{Size: size, client: client, url: url, pages: map[int64][]byte{},
		resolve: func() (string, error) { return url, nil }}
}

// OpenRemote resolves name and reads its size.
func (m *MAST) OpenRemote(ctx context.Context, name string) (*RemoteFile, error) {
	rf := &RemoteFile{client: m.client(), pages: map[int64][]byte{},
		resolve: func() (string, error) { return m.productURL(ctx, name) }}
	u, err := rf.resolve()
	if err != nil {
		return nil, err
	}
	rf.url = u
	// size from a one-byte range
	b, total, err := rf.get(0, 0)
	if err != nil {
		return nil, err
	}
	_ = b
	rf.Size = total
	return rf, nil
}

// get reads one byte range. A stalled read gives up after rangeTimeout and
// is tried again, so one hung connection cannot hold up a download for long.
func (rf *RemoteFile) get(from, to int64) ([]byte, int64, error) {
	var err error
	for try := 0; try < 3; try++ {
		var b []byte
		var total int64
		if b, total, err = rf.getOnce(from, to); err == nil {
			return b, total, nil
		}
		if !errors.Is(err, context.DeadlineExceeded) && !isNetErr(err) {
			return nil, 0, err
		}
	}
	return nil, 0, err
}

const rangeTimeout = 2 * time.Minute

func isNetErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (rf *RemoteFile) getOnce(from, to int64) ([]byte, int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), rangeTimeout)
	defer cancel()
	for attempt := 0; attempt < 2; attempt++ {
		rf.mu.Lock()
		u := rf.url
		rf.mu.Unlock()
		req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
		// MAST's S3 links spell out ":443"; the signature covers the host
		// without it, and Go would send the port in Host (SignatureDoesNotMatch).
		if req.URL.Port() == "443" {
			req.Host = req.URL.Hostname()
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
		if runtime.GOOS != "js" { // in a browser it would ask S3 for a header it does not allow
			req.Header.Set("User-Agent", "roman-photo/1")
		}
		resp, err := rf.client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		if (resp.StatusCode == 403 || resp.StatusCode == 400) && attempt == 0 {
			resp.Body.Close()
			nu, err := rf.resolve() // the signed URL expired
			if err != nil {
				return nil, 0, err
			}
			rf.mu.Lock()
			rf.url = nu
			rf.mu.Unlock()
			continue
		}
		if resp.StatusCode != 206 {
			resp.Body.Close()
			return nil, 0, fmt.Errorf("range read: HTTP %d (want 206)", resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, 0, err
		}
		var total int64
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			if i := strings.LastIndexByte(cr, '/'); i >= 0 {
				total, _ = strconv.ParseInt(cr[i+1:], 10, 64)
			}
		}
		rf.mu.Lock()
		rf.Fetched += int64(len(body))
		if rf.OnRead != nil {
			rf.OnRead(rf.Fetched)
		}
		rf.mu.Unlock()
		return body, total, nil
	}
	return nil, 0, errors.New("range read failed")
}

// getParallel fills p with the bytes at off, in chunks fetched side by side.
func (rf *RemoteFile) getParallel(p []byte, off int64) error {
	type piece struct{ at, n int }
	work := make(chan piece)
	errs := make(chan error, remoteParallel)
	var wg sync.WaitGroup
	for range remoteParallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for pc := range work {
				b, _, err := rf.get(off+int64(pc.at), off+int64(pc.at+pc.n)-1)
				if err == nil && len(b) != pc.n {
					err = fmt.Errorf("range read: got %d bytes, want %d", len(b), pc.n)
				}
				if err != nil {
					errs <- err
					for range work { // drain, so the sender can finish
					}
					return
				}
				copy(p[pc.at:], b)
			}
		}()
	}
	for at := 0; at < len(p); at += remoteChunk {
		work <- piece{at, min(remoteChunk, len(p)-at)}
	}
	close(work)
	wg.Wait()
	select {
	case err := <-errs:
		return err
	default:
		return nil
	}
}

// ReadAt implements io.ReaderAt. Small reads go through 1 MB cached pages;
// big reads (arrays) are fetched in one range.
func (rf *RemoteFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= rf.Size {
		return 0, io.EOF
	}
	end := min(off+int64(len(p)), rf.Size)
	if end-off > 4*remotePage {
		n := int(end - off)
		if err := rf.getParallel(p[:n], off); err != nil {
			return 0, err
		}
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}
	n := 0
	for pos := off; pos < end; {
		pg := pos / remotePage * remotePage
		b, ok := rf.pages[pg]
		if !ok {
			var err error
			if b, _, err = rf.get(pg, min(pg+remotePage, rf.Size)-1); err != nil {
				return n, err
			}
			rf.pages[pg] = b
		}
		c := copy(p[n:], b[pos-pg:])
		n += c
		pos += int64(c)
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
