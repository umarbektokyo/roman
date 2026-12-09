package social

import (
	"net/http"
	"time"
)

// Report is a notice that a post or comment breaks the rules (EU DSA art. 16).
// The admin hides the content, with a reason the author sees (art. 17), or
// dismisses the report.
type Report struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`   // post | comment
	Target   string    `json:"target"` // post or comment ID
	Reporter string    `json:"reporter"`
	Reason   string    `json:"reason"` // one of reportReasons
	Note     string    `json:"note,omitempty"`
	At       time.Time `json:"at"`
	Closed   time.Time `json:"closed,omitempty"`
	Action   string    `json:"action,omitempty"` // hidden | dismissed
}

var reportReasons = map[string]string{
	"spam":       "Spam or advertising",
	"abuse":      "Harassment or hate",
	"illegal":    "Illegal content",
	"privacy":    "Someone's personal information",
	"misleading": "Presents simulated data as real",
	"other":      "Something else",
}

func (s *Service) report(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil {
		fail(w, 401, "log in to report")
		return
	}
	var b struct {
		Kind, Target, Reason, Note string
	}
	if !decode(w, r, &b) {
		return
	}
	if _, ok := reportReasons[b.Reason]; !ok || (b.Kind != "post" && b.Kind != "comment") {
		fail(w, 400, "pick a reason")
		return
	}
	if !s.commenting.allow(me.ID) {
		fail(w, 429, "slow down")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	if s.contentLocked(b.Kind, b.Target) == nil {
		fail(w, 404, "it's gone already")
		return
	}
	for _, rp := range s.st.db.Reports {
		if rp.Reporter == me.ID && rp.Target == b.Target && rp.Closed.IsZero() {
			writeJSON(w, 200, map[string]any{"ok": "Already reported. Thanks."})
			return
		}
	}
	s.st.db.Reports = append(s.st.db.Reports, &Report{ID: newID(), Kind: b.Kind, Target: b.Target, Reporter: me.ID,
		Reason: b.Reason, Note: cleanText(b.Note, 500), At: time.Now().UTC()})
	if err := s.st.saveLocked(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": "Reported. A moderator will look at it."})
}

// contentLocked finds a live post or comment: (post, comment) with one set.
func (s *Service) contentLocked(kind, id string) any {
	if kind == "post" {
		if p := s.st.post(id); p != nil && !p.Deleted {
			return p
		}
		return nil
	}
	for _, c := range s.st.db.Comments {
		if c.ID == id && !c.Deleted {
			return c
		}
	}
	return nil
}

type reportView struct {
	*Report
	ReasonText string `json:"reasonText"`
	By         string `json:"by"`
	Author     string `json:"author"`
	Text       string `json:"text"` // the comment, or the post title
	Link       string `json:"link"`
	Count      int    `json:"count"` // open reports on the same thing
}

func (s *Service) adminReports(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil || !s.isAdmin(me) {
		fail(w, 403, "moderators only")
		return
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	count := map[string]int{}
	for _, rp := range s.st.db.Reports {
		if rp.Closed.IsZero() {
			count[rp.Target]++
		}
	}
	out, seen := []reportView{}, map[string]bool{}
	for i := len(s.st.db.Reports) - 1; i >= 0; i-- {
		rp := s.st.db.Reports[i]
		if !rp.Closed.IsZero() || seen[rp.Target] {
			continue
		}
		seen[rp.Target] = true
		v := reportView{Report: rp, ReasonText: reportReasons[rp.Reason], Count: count[rp.Target]}
		if u := s.st.userByID(rp.Reporter); u != nil {
			v.By = u.Handle
		}
		switch c := s.contentLocked(rp.Kind, rp.Target).(type) {
		case *Post:
			v.Text, v.Link = c.Title, "/p/"+c.ID
			if a := s.st.userByID(c.UserID); a != nil {
				v.Author = a.Handle
			}
		case *Comment:
			v.Text, v.Link = c.Text, "/p/"+c.PostID
			if a := s.st.userByID(c.UserID); a != nil {
				v.Author = a.Handle
			}
		default:
			v.Text = "(already removed)"
		}
		out = append(out, v)
	}
	writeJSON(w, 200, map[string]any{"reports": out})
}

// adminDecide closes every open report on the same content: hide it (with a
// reason the author sees) or dismiss.
func (s *Service) adminDecide(w http.ResponseWriter, r *http.Request) {
	me := s.current(w, r)
	if me == nil || !s.isAdmin(me) {
		fail(w, 403, "moderators only")
		return
	}
	var b struct {
		Action, Why string
	}
	if !decode(w, r, &b) {
		return
	}
	if b.Action != "hidden" && b.Action != "dismissed" {
		fail(w, 400, "action: hidden or dismissed")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	var rp *Report
	for _, x := range s.st.db.Reports {
		if x.ID == r.PathValue("id") {
			rp = x
		}
	}
	if rp == nil {
		fail(w, 404, "no such report")
		return
	}
	why := cleanText(b.Why, 300)
	if why == "" {
		why = reportReasons[rp.Reason]
	}
	if b.Action == "hidden" {
		switch c := s.contentLocked(rp.Kind, rp.Target).(type) {
		case *Post:
			c.Deleted, c.Gone, c.Why = true, "moderator", why
		case *Comment:
			c.Deleted, c.Gone = true, "moderator"
		}
	}
	now := time.Now().UTC()
	for _, x := range s.st.db.Reports {
		if x.Target == rp.Target && x.Closed.IsZero() {
			x.Closed, x.Action = now, b.Action
		}
	}
	if err := s.st.saveLocked(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
