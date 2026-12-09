package social

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The account side of GDPR: consent at signup, recovery without email,
// download everything, delete everything (7 days to change your mind), and
// sign out other devices. docs/PRODUCT.md lists what is stored and why.

// termsVersion changes when /terms or /privacy change in a way people must
// accept again.
const termsVersion = "2026-12-09"

const (
	deleteGrace   = 7 * 24 * time.Hour
	recoveryCodes = 8
	reportKeep    = 183 * 24 * time.Hour // closed reports, then removed
)

// recovery codes: 12 characters from an alphabet without look-alikes (60 bits),
// shown as xxxx-xxxx-xxxx. Stored as SHA-256: they are random, not passwords.
const codeAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func newRecoveryCodes() (plain, hashes []string) {
	for range recoveryCodes {
		b := make([]byte, 12)
		rand.Read(b)
		var sb strings.Builder
		for i, c := range b {
			if i > 0 && i%4 == 0 {
				sb.WriteByte('-')
			}
			sb.WriteByte(codeAlphabet[int(c)%len(codeAlphabet)])
		}
		plain = append(plain, sb.String())
		hashes = append(hashes, hashCode(sb.String()))
	}
	return plain, hashes
}

func hashCode(c string) string {
	c = strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(c)))
	h := sha256.Sum256([]byte("roman-recovery:" + c))
	return hex.EncodeToString(h[:])
}

// recover: a recovery code plus a new password logs you in. Each code works once.
func (s *Service) recoverAccount(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Handle   string `json:"handle"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decode(w, r, &b) {
		return
	}
	b.Handle = strings.ToLower(strings.TrimSpace(b.Handle))
	ip := clientIP(r)
	if s.ipFail.blocked(ip) || s.loginFail.blocked(b.Handle) {
		fail(w, 429, "too many tries; wait 15 minutes")
		return
	}
	if msg := passwordProblem(b.Password); msg != "" {
		fail(w, 400, msg)
		return
	}
	want := hashCode(b.Code)
	s.st.mu.Lock()
	u := s.st.userByHandle(b.Handle)
	idx := -1
	if u != nil {
		for i, h := range u.Recovery {
			if subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
				idx = i
			}
		}
	}
	if idx < 0 {
		s.st.mu.Unlock()
		s.loginFail.allow(b.Handle)
		s.ipFail.allow(ip)
		fail(w, 401, "that handle and code don't match (each code works once)")
		return
	}
	u.Recovery = append(u.Recovery[:idx:idx], u.Recovery[idx+1:]...)
	left := len(u.Recovery)
	s.st.mu.Unlock()
	if err := s.setPassword(u, b.Password); err != nil { // also ends other sessions
		fail(w, 500, "could not save")
		return
	}
	s.loginFail.reset(b.Handle)
	restored := s.cancelDeletion(u)
	s.setSession(w, r, u)
	s.st.mu.RLock()
	v := s.viewUser(u)
	s.st.mu.RUnlock()
	writeJSON(w, 200, map[string]any{"user": v, "codesLeft": left, "restored": restored})
}

// newCodes replaces your recovery codes (old ones stop working). Needs the password.
func (s *Service) newCodes(w http.ResponseWriter, r *http.Request) {
	u := s.current(w, r)
	if u == nil {
		fail(w, 401, "log in first")
		return
	}
	var b struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &b) {
		return
	}
	if !checkPassword(u, b.Password) {
		fail(w, 401, "wrong password")
		return
	}
	plain, hashes := newRecoveryCodes()
	s.st.mu.Lock()
	u.Recovery = hashes
	err := s.st.saveLocked()
	s.st.mu.Unlock()
	if err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"codes": plain})
}

// export: everything stored about you, as one JSON download (GDPR art. 15, 20).
func (s *Service) export(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in first")
		return
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	u := s.st.userByID(me.ID)
	type postOut struct {
		*Post
		Image string `json:"image"`
	}
	posts, comments, liked, events := []postOut{}, []*Comment{}, []string{}, []*Event{}
	for _, p := range s.st.db.Posts {
		if p.UserID == u.ID {
			posts = append(posts, postOut{p, "/img/" + p.ID + ".jpg"})
		}
		for _, l := range p.Likes {
			if l == u.ID {
				liked = append(liked, p.ID)
			}
		}
	}
	for _, c := range s.st.db.Comments {
		if c.UserID == u.ID {
			comments = append(comments, c)
		}
	}
	for _, e := range s.st.db.Events {
		if e.Actor == u.ID || e.Target == u.ID {
			events = append(events, e)
		}
	}
	following := []string{}
	for _, id := range u.Following {
		if f := s.st.userByID(id); f != nil {
			following = append(following, f.Handle)
		}
	}
	reports := []*Report{}
	for _, rp := range s.st.db.Reports {
		if rp.Reporter == u.ID {
			reports = append(reports, rp)
		}
	}
	out := map[string]any{
		"exported": time.Now().UTC(),
		"about":    "Everything this site stores about your account. Your password is stored only as a PBKDF2 hash and recovery codes only as SHA-256, so neither appears here. IP addresses are never written to disk.",
		"account": map[string]any{"id": u.ID, "handle": u.Handle, "name": u.Name, "bio": u.Bio, "created": u.Created,
			"termsAccepted": u.TermsAt, "termsVersion": u.TermsV, "recoveryCodesLeft": len(u.Recovery),
			"activitySeenAt": u.SeenAt, "deletionDue": u.DeleteAt},
		"posts": posts, "comments": comments, "liked": liked, "following": following,
		"activity": events, "reports": reports,
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="roman-%s-%s.json"`, u.Handle, time.Now().UTC().Format("2006-01-02")))
	writeJSON(w, 200, out)
}

// deleteAccount schedules removal in 7 days and hides everything at once.
// Logging in (or recovering) before then cancels it (GDPR art. 17).
func (s *Service) deleteAccount(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in first")
		return
	}
	var b struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &b) {
		return
	}
	if !checkPassword(me, b.Password) {
		fail(w, 401, "wrong password")
		return
	}
	s.st.mu.Lock()
	u := s.st.userByID(me.ID)
	u.DeleteAt = time.Now().UTC().Add(deleteGrace)
	u.Gen++ // every device is logged out
	for _, p := range s.st.db.Posts {
		if p.UserID == u.ID && !p.Deleted {
			p.Deleted, p.Gone = true, "account"
		}
	}
	for _, c := range s.st.db.Comments {
		if c.UserID == u.ID && !c.Deleted {
			c.Deleted, c.Gone = true, "account"
		}
	}
	err := s.st.saveLocked()
	due := u.DeleteAt
	s.st.mu.Unlock()
	if err != nil {
		fail(w, 500, "could not save")
		return
	}
	clearSession(w, r)
	writeJSON(w, 200, map[string]any{"deleteAt": due})
}

// cancelDeletion undoes a pending deletion (on login). Reports whether it did.
func (s *Service) cancelDeletion(u *User) bool {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	if u.DeleteAt.IsZero() {
		return false
	}
	u.DeleteAt = time.Time{}
	for _, p := range s.st.db.Posts {
		if p.UserID == u.ID && p.Gone == "account" {
			p.Deleted, p.Gone = false, ""
		}
	}
	for _, c := range s.st.db.Comments {
		if c.UserID == u.ID && c.Gone == "account" {
			c.Deleted, c.Gone = false, ""
		}
	}
	_ = s.st.saveLocked()
	return true
}

// purge removes accounts whose grace period is over, with everything that
// names them, and old closed reports. Runs at start and every hour.
func (s *Service) purge(now time.Time) int {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	gone := map[string]bool{}
	users := s.st.db.Users[:0]
	for _, u := range s.st.db.Users {
		if !u.DeleteAt.IsZero() && now.After(u.DeleteAt) {
			gone[u.ID] = true
			continue
		}
		users = append(users, u)
	}
	s.st.db.Users = users
	cutoff := now.Add(-reportKeep)
	reports, dropped := s.st.db.Reports[:0], 0
	for _, rp := range s.st.db.Reports {
		if gone[rp.Reporter] || (!rp.Closed.IsZero() && rp.Closed.Before(cutoff)) {
			dropped++
			continue
		}
		reports = append(reports, rp)
	}
	s.st.db.Reports = reports
	if len(gone) == 0 {
		if dropped > 0 {
			_ = s.st.saveLocked()
		}
		return 0
	}
	posts := s.st.db.Posts[:0]
	for _, p := range s.st.db.Posts {
		if gone[p.UserID] {
			for _, f := range []string{p.ID + ".jpg", p.ID + ".t.jpg"} {
				os.Remove(filepath.Join(s.cfg.Dir, "img", f))
			}
			continue
		}
		likes := []string{}
		for _, l := range p.Likes {
			if !gone[l] {
				likes = append(likes, l)
			}
		}
		p.Likes = likes
		posts = append(posts, p)
	}
	s.st.db.Posts = posts
	comments := s.st.db.Comments[:0]
	for _, c := range s.st.db.Comments {
		if !gone[c.UserID] && s.st.post(c.PostID) != nil {
			comments = append(comments, c)
		}
	}
	s.st.db.Comments = comments
	events := s.st.db.Events[:0]
	for _, e := range s.st.db.Events {
		if !gone[e.Actor] && !gone[e.Target] {
			events = append(events, e)
		}
	}
	s.st.db.Events = events
	for _, u := range s.st.db.Users {
		f := u.Following[:0]
		for _, id := range u.Following {
			if !gone[id] {
				f = append(f, id)
			}
		}
		u.Following = f
	}
	if err := s.st.saveLocked(); err != nil {
		log.Printf("social: purge: %v", err)
	}
	return len(gone)
}

// endSessions logs out every other device (this one stays logged in).
func (s *Service) endSessions(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in first")
		return
	}
	s.st.mu.Lock()
	u := s.st.userByID(me.ID)
	u.Gen++
	err := s.st.saveLocked()
	s.st.mu.Unlock()
	if err != nil {
		fail(w, 500, "could not save")
		return
	}
	s.setSession(w, r, u)
	writeJSON(w, 200, map[string]any{"ok": "Other devices are logged out."})
}

func passwordProblem(pw string) string {
	if n := len([]rune(pw)); n < minPassword || len(pw) > maxPassword {
		return fmt.Sprintf("password: at least %d characters", minPassword)
	}
	return ""
}
