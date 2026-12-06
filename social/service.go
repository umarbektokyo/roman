package social

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/umarbektokyo/roman/core/export"
)

// Rendered is what the image server hands back for a recipe.
type Rendered struct {
	Img          export.RGB
	Dataset      string
	DatasetTitle string
	Region       string
	RegionName   string
	Credit       string
	Label        string // set for synthetic or simulated data
	Params       json.RawMessage
}

// RenderFunc renders params against a loaded frame (by its key).
type RenderFunc func(key string, params json.RawMessage) (*Rendered, error)

// Config wires the service. Admin is the handle with moderator rights;
// AdminPassword (if set) creates that account on first start.
type Config struct {
	Dir           string
	Key           []byte // HMAC key for sessions; empty = generated in Dir/session.key
	Admin         string
	AdminPassword string
	Render        RenderFunc
	Page          []byte // feed.html; "<!--og-->" is replaced with link-preview tags
}

// Service holds the store and limits.
type Service struct {
	cfg       Config
	st        *store
	key       []byte
	loginFail *limiter // per handle: 5 wrong passwords / 15 min
	ipFail    *limiter // per IP: 30 wrong passwords / hour
	signups   *limiter // per IP: 5 accounts / hour
	posting   *limiter // per user: 30 posts / day
	liking    *limiter // per user: 600 likes / hour
}

var reserved = map[string]bool{"admin": true, "root": true, "roman": true, "nasa": true, "stsci": true, "ipac": true, "irsa": true,
	"official": true, "system": true, "feed": true, "login": true, "settings": true, "api": true, "support": true, "moderator": true}

// New opens (or creates) the store under cfg.Dir.
func New(cfg Config) (*Service, error) {
	st, err := openStore(cfg.Dir)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, st: st, key: cfg.Key,
		loginFail: newLimiter(5, 15*time.Minute), ipFail: newLimiter(30, time.Hour),
		signups: newLimiter(5, time.Hour), posting: newLimiter(30, 24*time.Hour), liking: newLimiter(600, time.Hour)}
	if len(s.key) == 0 {
		if s.key, err = loadKey(filepath.Join(cfg.Dir, "session.key")); err != nil {
			return nil, err
		}
	}
	if cfg.Admin != "" && cfg.AdminPassword != "" {
		st.mu.Lock()
		if st.userByHandle(cfg.Admin) == nil {
			salt := newSalt()
			st.db.Users = append(st.db.Users, &User{ID: newID(), Handle: cfg.Admin, Salt: salt,
				Hash: hashPassword(cfg.AdminPassword, salt, pbkdfIter), Iter: pbkdfIter, Created: time.Now().UTC()})
			err = st.saveLocked()
			log.Printf("social: created admin account %q", cfg.Admin)
		}
		st.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func loadKey(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil && len(b) >= 32 {
		return b, nil
	}
	b := make([]byte, 32)
	rand.Read(b)
	return b, os.WriteFile(path, b, 0o600)
}

// Register adds the API, image and page routes.
func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("POST /api/signup", mutating(s.signup))
	mux.HandleFunc("POST /api/login", mutating(s.login))
	mux.HandleFunc("POST /api/logout", mutating(s.logout))
	mux.HandleFunc("POST /api/password", mutating(s.password))
	mux.HandleFunc("POST /api/admin/reset", mutating(s.adminReset))
	mux.HandleFunc("GET /api/feed", s.feed)
	mux.HandleFunc("GET /api/sky/{dataset}", s.sky)
	mux.HandleFunc("GET /api/posts/{id}", s.getPost)
	mux.HandleFunc("POST /api/posts", mutating(s.createPost))
	mux.HandleFunc("DELETE /api/posts/{id}", mutating(s.deletePost))
	mux.HandleFunc("POST /api/posts/{id}/restore", mutating(s.restorePost))
	mux.HandleFunc("POST /api/posts/{id}/like", mutating(s.like))
	mux.HandleFunc("GET /img/{file}", s.image)
	for _, p := range []string{"GET /feed", "GET /p/{id}", "GET /u/{handle}", "GET /login", "GET /settings"} {
		mux.HandleFunc(p, s.page)
	}
}

// mutating rejects requests without our header: a cross-site form or image
// can't set it, so this (with SameSite=Lax cookies) stops CSRF.
func mutating(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Requested-With") != "roman" {
			http.Error(w, "missing X-Requested-With: roman", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		fail(w, 400, "bad request body")
		return false
	}
	return true
}

// ---- accounts ----

type userView struct {
	Handle  string    `json:"handle"`
	Admin   bool      `json:"admin"`
	Created time.Time `json:"created"`
	Posts   int       `json:"posts"`
}

func (s *Service) viewUser(u *User) userView {
	n := 0
	for _, p := range s.st.db.Posts {
		if p.UserID == u.ID && !p.Deleted {
			n++
		}
	}
	return userView{Handle: u.Handle, Admin: s.isAdmin(u), Created: u.Created, Posts: n}
}

func (s *Service) isAdmin(u *User) bool {
	return u != nil && s.cfg.Admin != "" && u.Handle == s.cfg.Admin
}

func (s *Service) me(w http.ResponseWriter, r *http.Request) {
	u := s.current(w, r)
	if u == nil {
		writeJSON(w, 200, map[string]any{"user": nil})
		return
	}
	s.st.mu.RLock()
	v := s.viewUser(u)
	s.st.mu.RUnlock()
	writeJSON(w, 200, map[string]any{"user": v})
}

type creds struct {
	Handle   string `json:"handle"`
	Password string `json:"password"`
}

func (s *Service) signup(w http.ResponseWriter, r *http.Request) {
	var c creds
	if !decode(w, r, &c) {
		return
	}
	c.Handle = strings.ToLower(strings.TrimSpace(c.Handle))
	switch {
	case !handleRE.MatchString(c.Handle):
		fail(w, 400, "handle: 3–20 characters, a–z, 0–9 or _")
		return
	case reserved[c.Handle]:
		fail(w, 400, "that handle is reserved")
		return
	case utf8.RuneCountInString(c.Password) < minPassword || len(c.Password) > maxPassword:
		fail(w, 400, fmt.Sprintf("password: at least %d characters", minPassword))
		return
	}
	if !s.signups.allow(clientIP(r)) {
		fail(w, 429, "too many new accounts from here; try again in an hour")
		return
	}
	salt := newSalt()
	hashSem <- struct{}{}
	hash := hashPassword(c.Password, salt, pbkdfIter)
	<-hashSem
	s.st.mu.Lock()
	if s.st.userByHandle(c.Handle) != nil {
		s.st.mu.Unlock()
		fail(w, 409, "that handle is taken")
		return
	}
	u := &User{ID: newID(), Handle: c.Handle, Salt: salt, Hash: hash, Iter: pbkdfIter, Created: time.Now().UTC()}
	s.st.db.Users = append(s.st.db.Users, u)
	err := s.st.saveLocked()
	v := s.viewUser(u)
	s.st.mu.Unlock()
	if err != nil {
		fail(w, 500, "could not save")
		return
	}
	s.setSession(w, r, u)
	writeJSON(w, 200, map[string]any{"user": v})
}

func (s *Service) login(w http.ResponseWriter, r *http.Request) {
	var c creds
	if !decode(w, r, &c) {
		return
	}
	c.Handle = strings.ToLower(strings.TrimSpace(c.Handle))
	ip := clientIP(r)
	if s.ipFail.blocked(ip) || s.loginFail.blocked(c.Handle) {
		fail(w, 429, "too many wrong passwords; wait 15 minutes")
		return
	}
	s.st.mu.RLock()
	u := s.st.userByHandle(c.Handle)
	s.st.mu.RUnlock()
	if u == nil {
		checkPassword(&User{Salt: make([]byte, 16), Hash: make([]byte, 32), Iter: pbkdfIter}, c.Password) // same time as a real check
	}
	if u == nil || !checkPassword(u, c.Password) {
		s.loginFail.allow(c.Handle)
		s.ipFail.allow(ip)
		fail(w, 401, "wrong handle or password")
		return
	}
	s.loginFail.reset(c.Handle)
	s.setSession(w, r, u)
	s.st.mu.RLock()
	v := s.viewUser(u)
	s.st.mu.RUnlock()
	writeJSON(w, 200, map[string]any{"user": v})
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	clearSession(w, r)
	writeJSON(w, 200, map[string]any{"user": nil})
}

func (s *Service) password(w http.ResponseWriter, r *http.Request) {
	u := s.current(nil, r)
	if u == nil {
		fail(w, 401, "log in first")
		return
	}
	var b struct{ Current, New string }
	if !decode(w, r, &b) {
		return
	}
	if s.loginFail.blocked(u.Handle) {
		fail(w, 429, "too many wrong passwords; wait 15 minutes")
		return
	}
	if !checkPassword(u, b.Current) {
		s.loginFail.allow(u.Handle)
		fail(w, 401, "current password is wrong")
		return
	}
	if utf8.RuneCountInString(b.New) < minPassword || len(b.New) > maxPassword {
		fail(w, 400, fmt.Sprintf("new password: at least %d characters", minPassword))
		return
	}
	s.setPassword(u, b.New)
	s.setSession(w, r, u) // this device stays signed in; others are signed out
	writeJSON(w, 200, map[string]string{"ok": "password changed; other devices are signed out"})
}

func (s *Service) setPassword(u *User, pw string) error {
	salt := newSalt()
	hashSem <- struct{}{}
	h := hashPassword(pw, salt, pbkdfIter)
	<-hashSem
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	u.Salt, u.Hash, u.Iter = salt, h, pbkdfIter
	u.Gen++
	return s.st.saveLocked()
}

// adminReset gives a user a new random password (shown once to the admin).
func (s *Service) adminReset(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(s.current(nil, r)) {
		fail(w, 403, "admins only")
		return
	}
	var b struct{ Handle string }
	if !decode(w, r, &b) {
		return
	}
	s.st.mu.RLock()
	u := s.st.userByHandle(strings.ToLower(b.Handle))
	s.st.mu.RUnlock()
	if u == nil {
		fail(w, 404, "no such user")
		return
	}
	raw := make([]byte, 12)
	rand.Read(raw)
	pw := base64.RawURLEncoding.EncodeToString(raw)
	if err := s.setPassword(u, pw); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]string{"password": pw})
}

// ---- posts ----

type postRef struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Author string `json:"author"`
}

type postView struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Author       string          `json:"author"`
	Created      time.Time       `json:"created"`
	Likes        int             `json:"likes"`
	Liked        bool            `json:"liked"`
	Mine         bool            `json:"mine"`
	CanDelete    bool            `json:"canDelete"`
	Deleted      bool            `json:"deleted"`
	Dataset      string          `json:"dataset"`
	DatasetTitle string          `json:"datasetTitle"`
	Region       string          `json:"region"`
	RegionName   string          `json:"regionName"`
	Credit       string          `json:"credit"`
	Label        string          `json:"label"`
	Params       json.RawMessage `json:"params"`
	W            int             `json:"w"`
	H            int             `json:"h"`
	Img          string          `json:"img"`
	Thumb        string          `json:"thumb"`
	RemixOf      *postRef        `json:"remixOf"`
	Remixes      int             `json:"remixes"`
}

// viewLocked builds the JSON view. Callers hold st.mu (read).
func (s *Service) viewLocked(p *Post, me *User) postView {
	v := postView{ID: p.ID, Title: p.Title, Created: p.Created, Likes: len(p.Likes), Deleted: p.Deleted,
		Dataset: p.Dataset, DatasetTitle: p.DatasetTitle, Region: p.Region, RegionName: p.RegionName,
		Credit: p.Credit, Label: p.Label, Params: p.Params, W: p.W, H: p.H,
		Img: "/img/" + p.ID + ".jpg", Thumb: "/img/" + p.ID + ".t.jpg"}
	if a := s.st.userByID(p.UserID); a != nil {
		v.Author = a.Handle
	}
	if me != nil {
		v.Mine = me.ID == p.UserID
		v.CanDelete = v.Mine || s.isAdmin(me)
		for _, id := range p.Likes {
			if id == me.ID {
				v.Liked = true
			}
		}
	}
	if p.RemixOf != "" {
		if o := s.st.post(p.RemixOf); o != nil && !o.Deleted {
			ref := &postRef{ID: o.ID, Title: o.Title}
			if a := s.st.userByID(o.UserID); a != nil {
				ref.Author = a.Handle
			}
			v.RemixOf = ref
		}
	}
	for _, q := range s.st.db.Posts {
		if q.RemixOf == p.ID && !q.Deleted {
			v.Remixes++
		}
	}
	return v
}

// sky returns, for each region of a dataset, its newest picture and how many
// there are, for the sky map's hover previews.
func (s *Service) sky(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	ds := r.PathValue("dataset")
	type cell struct {
		Post postView `json:"post"`
		N    int      `json:"n"`
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	newest := map[string]*Post{}
	count := map[string]int{}
	for _, p := range s.st.db.Posts {
		if p.Deleted || p.Dataset != ds {
			continue
		}
		count[p.Region]++
		if q := newest[p.Region]; q == nil || p.Created.After(q.Created) {
			newest[p.Region] = p
		}
	}
	out := map[string]cell{}
	for g, p := range newest {
		out[g] = cell{Post: s.viewLocked(p, me), N: count[g]}
	}
	writeJSON(w, 200, map[string]any{"regions": out})
}

func (s *Service) feed(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 60 {
		limit = 24
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	offset = max(offset, 0)
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	var uid string
	if h := q.Get("user"); h != "" {
		u := s.st.userByHandle(strings.ToLower(h))
		if u == nil {
			fail(w, 404, "no such user")
			return
		}
		uid = u.ID
	}
	list := []*Post{}
	for _, p := range s.st.db.Posts {
		if !p.Deleted && (uid == "" || p.UserID == uid) {
			list = append(list, p)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if q.Get("sort") == "top" && len(list[i].Likes) != len(list[j].Likes) {
			return len(list[i].Likes) > len(list[j].Likes)
		}
		return list[i].Created.After(list[j].Created)
	})
	out := []postView{}
	for i := offset; i < len(list) && i < offset+limit; i++ {
		out = append(out, s.viewLocked(list[i], me))
	}
	next := -1
	if offset+limit < len(list) {
		next = offset + limit
	}
	resp := map[string]any{"posts": out, "next": next}
	if uid != "" {
		resp["user"] = s.viewUser(s.st.userByID(uid))
	}
	writeJSON(w, 200, resp)
}

func (s *Service) getPost(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	p := s.st.post(r.PathValue("id"))
	if p == nil || (p.Deleted && (me == nil || (me.ID != p.UserID && !s.isAdmin(me)))) {
		fail(w, 404, "no such post")
		return
	}
	remixes := []postView{}
	for _, q := range s.st.db.Posts {
		if q.RemixOf == p.ID && !q.Deleted && len(remixes) < 24 {
			remixes = append(remixes, s.viewLocked(q, me))
		}
	}
	writeJSON(w, 200, map[string]any{"post": s.viewLocked(p, me), "remixes": remixes})
}

// cleanText trims, drops control characters and limits length.
func cleanText(t string, maxRunes int) string {
	t = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '‮' || r == '‭' {
			return -1
		}
		return r
	}, strings.TrimSpace(t))
	if utf8.RuneCountInString(t) > maxRunes {
		t = string([]rune(t)[:maxRunes])
	}
	return strings.TrimSpace(t)
}

func (s *Service) createPost(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in to post")
		return
	}
	var b struct {
		Key     string          `json:"key"`
		Params  json.RawMessage `json:"params"`
		Title   string          `json:"title"`
		RemixOf string          `json:"remixOf"`
	}
	if !decode(w, r, &b) {
		return
	}
	b.Title = cleanText(b.Title, 80)
	if b.Title == "" {
		fail(w, 400, "give it a title")
		return
	}
	if !s.posting.allow(me.ID) {
		fail(w, 429, "that's 30 posts today; try again tomorrow")
		return
	}
	out, err := s.cfg.Render(b.Key, b.Params)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	id := newID()
	big, small := export.Fit(out.Img, 1600), export.Fit(out.Img, 640)
	for _, f := range []struct {
		name string
		img  export.RGB
		q    int
	}{{id + ".jpg", big, 90}, {id + ".t.jpg", small, 85}} {
		var buf bytes.Buffer
		if err := export.JPEG(&buf, f.img, f.q); err != nil {
			fail(w, 500, "could not encode image")
			return
		}
		if err := os.WriteFile(filepath.Join(s.cfg.Dir, "img", f.name), buf.Bytes(), 0o644); err != nil {
			fail(w, 500, "could not save image")
			return
		}
	}
	p := &Post{ID: id, UserID: me.ID, Title: b.Title, Dataset: out.Dataset, DatasetTitle: out.DatasetTitle,
		Region: out.Region, RegionName: out.RegionName, Credit: out.Credit, Label: out.Label, Params: out.Params,
		W: big.W, H: big.H, Created: time.Now().UTC(), Likes: []string{}}
	s.st.mu.Lock()
	if b.RemixOf != "" && s.st.post(b.RemixOf) != nil {
		p.RemixOf = b.RemixOf
	}
	s.st.db.Posts = append(s.st.db.Posts, p)
	err = s.st.saveLocked()
	s.st.mu.Unlock()
	if err != nil {
		fail(w, 500, "could not save")
		return
	}
	s.st.mu.RLock()
	v := s.viewLocked(p, me)
	s.st.mu.RUnlock()
	writeJSON(w, 200, map[string]any{"post": v})
}

func (s *Service) setDeleted(w http.ResponseWriter, r *http.Request, del bool) {
	me := s.current(w, r)
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	p := s.st.post(r.PathValue("id"))
	if p == nil {
		fail(w, 404, "no such post")
		return
	}
	if me == nil || (me.ID != p.UserID && !s.isAdmin(me)) {
		fail(w, 403, "not your post")
		return
	}
	p.Deleted = del
	if err := s.st.saveLocked(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"post": s.viewLocked(p, me)})
}

func (s *Service) deletePost(w http.ResponseWriter, r *http.Request)  { s.setDeleted(w, r, true) }
func (s *Service) restorePost(w http.ResponseWriter, r *http.Request) { s.setDeleted(w, r, false) }

func (s *Service) like(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in to like")
		return
	}
	var b struct {
		On bool `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if !s.liking.allow(me.ID) {
		fail(w, 429, "slow down")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	p := s.st.post(r.PathValue("id"))
	if p == nil || p.Deleted {
		fail(w, 404, "no such post")
		return
	}
	likes := []string{}
	for _, id := range p.Likes {
		if id != me.ID {
			likes = append(likes, id)
		}
	}
	if b.On {
		likes = append(likes, me.ID)
	}
	p.Likes = likes
	if err := s.st.saveLocked(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"post": s.viewLocked(p, me)})
}

var imgRE = regexp.MustCompile(`^([a-z2-9]{12})(\.t)?\.jpg$`)

func (s *Service) image(w http.ResponseWriter, r *http.Request) {
	m := imgRE.FindStringSubmatch(r.PathValue("file"))
	if m == nil {
		http.NotFound(w, r)
		return
	}
	s.st.mu.RLock()
	p := s.st.post(m[1])
	s.st.mu.RUnlock()
	if p == nil || p.Deleted {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, filepath.Join(s.cfg.Dir, "img", m[0]))
}

// page serves the sharing UI. Post pages get Open Graph tags so a pasted
// link shows the picture.
func (s *Service) page(w http.ResponseWriter, r *http.Request) {
	og := ""
	if id := r.PathValue("id"); id != "" {
		s.st.mu.RLock()
		p := s.st.post(id)
		var title, desc string
		if p != nil && !p.Deleted {
			author := ""
			if a := s.st.userByID(p.UserID); a != nil {
				author = a.Handle
			}
			title = p.Title + " · @" + author
			desc = p.DatasetTitle + " · " + p.RegionName + ". "
			if p.Label != "" {
				desc += p.Label + ". "
			}
			desc += p.Credit
		}
		s.st.mu.RUnlock()
		if p != nil && title != "" {
			scheme := "http"
			if isHTTPS(r) {
				scheme = "https"
			}
			base := scheme + "://" + r.Host
			e := html.EscapeString
			og = fmt.Sprintf(`<meta property="og:type" content="article">
<meta property="og:title" content="%s">
<meta property="og:description" content="%s">
<meta property="og:image" content="%s/img/%s.jpg">
<meta property="og:image:width" content="%d"><meta property="og:image:height" content="%d">
<meta property="og:url" content="%s/p/%s">
<meta name="twitter:card" content="summary_large_image">
<title>%s</title>`, e(title), e(desc), base, p.ID, p.W, p.H, base, p.ID, e(title))
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(bytes.Replace(s.cfg.Page, []byte("<!--og-->"), []byte(og), 1))
}

// ErrNotLoaded is returned by a RenderFunc when the frame is gone from memory.
var ErrNotLoaded = errors.New("that image is no longer loaded on the server; reload it and post again")
