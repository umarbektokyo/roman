package social

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// Comment is a short reply under a post.
type Comment struct {
	ID      string    `json:"id"`
	PostID  string    `json:"post"`
	UserID  string    `json:"user"`
	Text    string    `json:"text"`
	Created time.Time `json:"created"`
	Deleted bool      `json:"deleted,omitempty"`
	Gone    string    `json:"gone,omitempty"` // "account" or "moderator", as on posts
}

// Event is something that happened to someone: a like, comment, remix or follow.
// Target is the user it is for; Post is set for post events.
type Event struct {
	Kind    string    `json:"kind"` // like | comment | remix | follow
	Actor   string    `json:"actor"`
	Target  string    `json:"target"`
	Post    string    `json:"post,omitempty"`
	Comment string    `json:"comment,omitempty"`
	At      time.Time `json:"at"`
}

const (
	maxComment = 500  // runes
	maxEvents  = 5000 // kept overall, oldest dropped first
)

// eventLocked records an event for target (not for your own actions). Callers hold st.mu.
func (s *Service) eventLocked(kind, actor, target, post, comment string) {
	if actor == target || target == "" {
		return
	}
	if kind == "like" { // a like toggled off and on again is one event
		for _, e := range s.st.db.Events {
			if e.Kind == "like" && e.Actor == actor && e.Post == post {
				e.At = time.Now().UTC()
				return
			}
		}
	}
	s.st.db.Events = append(s.st.db.Events, &Event{Kind: kind, Actor: actor, Target: target, Post: post, Comment: comment, At: time.Now().UTC()})
	if n := len(s.st.db.Events); n > maxEvents {
		s.st.db.Events = append([]*Event(nil), s.st.db.Events[n-maxEvents:]...)
	}
}

func (s *Service) follows(u *User, id string) bool {
	for _, f := range u.Following {
		if f == id {
			return true
		}
	}
	return false
}

func (s *Service) followersLocked(id string) int {
	n := 0
	for _, u := range s.st.db.Users {
		if s.follows(u, id) {
			n++
		}
	}
	return n
}

func (s *Service) commentCountLocked(post string) int {
	n := 0
	for _, c := range s.st.db.Comments {
		if c.PostID == post && !c.Deleted {
			n++
		}
	}
	return n
}

type commentView struct {
	ID        string    `json:"id"`
	Author    string    `json:"author"`
	Name      string    `json:"name"`
	Text      string    `json:"text"`
	Created   time.Time `json:"created"`
	CanDelete bool      `json:"canDelete"`
}

func (s *Service) commentViewLocked(c *Comment, me *User, postOwner string) commentView {
	v := commentView{ID: c.ID, Text: c.Text, Created: c.Created}
	if a := s.st.userByID(c.UserID); a != nil {
		v.Author, v.Name = a.Handle, a.Name
	}
	v.CanDelete = me != nil && (me.ID == c.UserID || me.ID == postOwner || s.isAdmin(me))
	return v
}

func (s *Service) listComments(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	p := s.st.post(r.PathValue("id"))
	if p == nil || p.Deleted {
		fail(w, 404, "no such post")
		return
	}
	out := []commentView{}
	for _, c := range s.st.db.Comments {
		if c.PostID == p.ID && !c.Deleted {
			out = append(out, s.commentViewLocked(c, me, p.UserID))
		}
	}
	writeJSON(w, 200, map[string]any{"comments": out})
}

func (s *Service) addComment(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in to comment")
		return
	}
	var b struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &b) {
		return
	}
	text := cleanComment(b.Text)
	if text == "" {
		fail(w, 400, "write something first")
		return
	}
	if !s.commenting.allow(me.ID) {
		fail(w, 429, "slow down: too many comments for now")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	p := s.st.post(r.PathValue("id"))
	if p == nil || p.Deleted {
		fail(w, 404, "no such post")
		return
	}
	c := &Comment{ID: newID(), PostID: p.ID, UserID: me.ID, Text: text, Created: time.Now().UTC()}
	s.st.db.Comments = append(s.st.db.Comments, c)
	s.eventLocked("comment", me.ID, p.UserID, p.ID, c.ID)
	if err := s.st.saveLocked(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"comment": s.commentViewLocked(c, me, p.UserID)})
}

func (s *Service) deleteComment(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in first")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	for _, c := range s.st.db.Comments {
		if c.ID != r.PathValue("id") || c.Deleted {
			continue
		}
		owner := ""
		if p := s.st.post(c.PostID); p != nil {
			owner = p.UserID
		}
		if me.ID != c.UserID && me.ID != owner && !s.isAdmin(me) {
			fail(w, 403, "not yours")
			return
		}
		c.Deleted = r.URL.Query().Get("undo") != "1"
		if err := s.st.saveLocked(); err != nil {
			fail(w, 500, "could not save")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	// undo of a delete
	if r.URL.Query().Get("undo") == "1" {
		for _, c := range s.st.db.Comments {
			if c.ID == r.PathValue("id") && c.Deleted && (c.UserID == me.ID || s.isAdmin(me)) {
				c.Deleted = false
				_ = s.st.saveLocked()
				writeJSON(w, 200, map[string]any{"ok": true})
				return
			}
		}
	}
	fail(w, 404, "no such comment")
}

func (s *Service) follow(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in to follow")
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
	u := s.st.userByHandle(strings.ToLower(r.PathValue("handle")))
	if u == nil {
		fail(w, 404, "no such user")
		return
	}
	if u.ID == me.ID {
		fail(w, 400, "that's you")
		return
	}
	me = s.st.userByID(me.ID) // the stored copy
	list := []string{}
	for _, f := range me.Following {
		if f != u.ID {
			list = append(list, f)
		}
	}
	if b.On {
		list = append(list, u.ID)
		s.eventLocked("follow", me.ID, u.ID, "", "")
	}
	me.Following = list
	if err := s.st.saveLocked(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"following": b.On, "followers": s.followersLocked(u.ID)})
}

type eventView struct {
	Kind    string    `json:"kind"`
	Actor   string    `json:"actor"`
	Post    *postRef  `json:"post"`
	Thumb   string    `json:"thumb,omitempty"`
	Comment string    `json:"comment,omitempty"`
	At      time.Time `json:"at"`
	Unread  bool      `json:"unread"`
}

// activity: what happened to me, newest first, and how much of it is new.
func (s *Service) activity(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in first")
		return
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	u := s.st.userByID(me.ID)
	out, unread := []eventView{}, 0
	for i := len(s.st.db.Events) - 1; i >= 0 && len(out) < 60; i-- {
		e := s.st.db.Events[i]
		if e.Target != me.ID {
			continue
		}
		a := s.st.userByID(e.Actor)
		if a == nil {
			continue
		}
		v := eventView{Kind: e.Kind, Actor: a.Handle, At: e.At, Unread: e.At.After(u.SeenAt)}
		if e.Post != "" {
			p := s.st.post(e.Post)
			if p == nil || p.Deleted {
				continue
			}
			v.Post = &postRef{ID: p.ID, Title: p.Title, Author: me.Handle}
			v.Thumb = "/img/" + p.ID + ".t.jpg"
			if e.Kind == "remix" { // the remix is the actor's post; link to it
				v.Post = &postRef{ID: e.Comment, Title: p.Title, Author: a.Handle}
				v.Thumb = "/img/" + e.Comment + ".t.jpg"
			}
		}
		if e.Kind == "comment" {
			for _, c := range s.st.db.Comments {
				if c.ID == e.Comment {
					if c.Deleted {
						v.Kind = ""
					}
					v.Comment = c.Text
				}
			}
			if v.Kind == "" {
				continue
			}
		}
		if v.Unread {
			unread++
		}
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	writeJSON(w, 200, map[string]any{"events": out, "unread": unread})
}

func (s *Service) activitySeen(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in first")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	u := s.st.userByID(me.ID)
	u.SeenAt = time.Now().UTC()
	if err := s.st.saveLocked(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// unreadLocked counts new events for u (shown as a dot in the header).
func (s *Service) unreadLocked(u *User) int {
	n := 0
	for _, e := range s.st.db.Events {
		if e.Target == u.ID && e.At.After(u.SeenAt) {
			n++
		}
	}
	return n
}

// cleanComment keeps up to maxComment runes and up to 6 lines.
func cleanComment(t string) string {
	t = strings.ReplaceAll(strings.TrimSpace(t), "\r", "")
	lines := strings.Split(t, "\n")
	if len(lines) > 6 {
		lines = append(lines[:5], strings.Join(lines[5:], " "))
	}
	out := []string{}
	for _, l := range lines {
		out = append(out, cleanText(l, maxComment))
	}
	t = strings.TrimSpace(strings.Join(out, "\n"))
	if r := []rune(t); len(r) > maxComment {
		t = string(r[:maxComment])
	}
	return t
}
