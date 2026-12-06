package social

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	cookieName  = "roman_session"
	sessionLife = 90 * 24 * time.Hour // sliding: renewed on use
	renewAfter  = 24 * time.Hour
	minPassword = 10
	maxPassword = 256
)

// pbkdfIter follows OWASP 2023 for PBKDF2-HMAC-SHA256 (tests lower it).
var pbkdfIter = 600_000

var handleRE = regexp.MustCompile(`^[a-z0-9_]{3,20}$`)

func hashPassword(pw string, salt []byte, iter int) []byte {
	k, _ := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	return k
}

func newSalt() []byte {
	b := make([]byte, 16)
	rand.Read(b)
	return b
}

// hashSem bounds concurrent PBKDF2 work (each is ~0.2 s of CPU).
var hashSem = make(chan struct{}, 4)

func checkPassword(u *User, pw string) bool {
	hashSem <- struct{}{}
	defer func() { <-hashSem }()
	return subtle.ConstantTimeCompare(hashPassword(pw, u.Salt, u.Iter), u.Hash) == 1
}

// session is what the cookie carries, signed with HMAC-SHA256.
type session struct {
	U string `json:"u"` // user ID
	G int    `json:"g"` // user's Gen at login
	E int64  `json:"e"` // expiry, unix seconds
}

func (s *Service) sign(v session) string {
	b, _ := json.Marshal(v)
	m := hmac.New(sha256.New, s.key)
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Service) verify(c string) (session, bool) {
	var v session
	p, sig, ok := strings.Cut(c, ".")
	if !ok {
		return v, false
	}
	b, err1 := base64.RawURLEncoding.DecodeString(p)
	got, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil {
		return v, false
	}
	m := hmac.New(sha256.New, s.key)
	m.Write(b)
	if !hmac.Equal(got, m.Sum(nil)) || json.Unmarshal(b, &v) != nil {
		return v, false
	}
	return v, time.Now().Unix() < v.E
}

func (s *Service) setSession(w http.ResponseWriter, r *http.Request, u *User) {
	exp := time.Now().Add(sessionLife)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.sign(session{U: u.ID, G: u.Gen, E: exp.Unix()}),
		Path: "/", Expires: exp, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)})
}

func clearSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// current returns the signed-in user (renewing the cookie when it's a day
// old), or nil.
func (s *Service) current(w http.ResponseWriter, r *http.Request) *User {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	v, ok := s.verify(c.Value)
	if !ok {
		return nil
	}
	s.st.mu.RLock()
	u := s.st.userByID(v.U)
	s.st.mu.RUnlock()
	if u == nil || u.Gen != v.G {
		return nil
	}
	if w != nil && time.Until(time.Unix(v.E, 0)) < sessionLife-renewAfter {
		s.setSession(w, r, u)
	}
	return u
}

// clientIP: Cloudflare's header when behind the tunnel, else the socket.
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// limiter counts events per key in a sliding window.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, hits: map[string][]time.Time{}}
}

// allow records one event and reports whether it is within the limit.
func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	h := l.hits[key]
	for len(h) > 0 && now.Sub(h[0]) > l.window {
		h = h[1:]
	}
	if len(h) >= l.max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	return true
}

// blocked reports whether key is over the limit without recording.
func (l *limiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, t := range l.hits[key] {
		if time.Since(t) <= l.window {
			n++
		}
	}
	return n >= l.max
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	delete(l.hits, key)
	l.mu.Unlock()
}
