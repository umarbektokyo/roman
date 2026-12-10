package social

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/umarbektokyo/roman/core/export"
)

type client struct {
	t  *testing.T
	ts *httptest.Server
	c  *http.Client
}

func newClient(t *testing.T, ts *httptest.Server) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, ts: ts, c: &http.Client{Jar: jar}}
}

// do sends JSON and decodes the reply into a map.
func (c *client) do(method, path, body string, csrf bool) (int, map[string]any) {
	req, _ := http.NewRequest(method, c.ts.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if csrf {
		req.Header.Set("X-Requested-With", "roman")
	}
	resp, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func setup(t *testing.T) (*Service, *httptest.Server) {
	pbkdfIter = 1000
	dir := t.TempDir()
	render := func(key string, p json.RawMessage) (*Rendered, error) {
		if key != "k1" {
			return nil, ErrNotLoaded
		}
		img := export.RGB{W: 40, H: 20, Pix: make([]float32, 3*40*20)}
		return &Rendered{Img: img, Dataset: "synth-deep", DatasetTitle: "Synthetic deep field", Region: "mosaic",
			RegionName: "All detectors", Credit: "made here", Label: "synthetic data · not a real observation", Params: p}, nil
	}
	s, err := New(Config{Dir: dir, Admin: "boss", AdminPassword: "boss-password-1", Render: render,
		Page: []byte("<head><!--og--></head>")})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return s, ts
}

func TestAccountsAndPosts(t *testing.T) {
	s, ts := setup(t)
	a := newClient(t, ts)

	if code, _ := a.do("POST", "/api/signup", `{"handle":"ann","password":"correct horse","adult":true,"terms":true}`, false); code != 403 {
		t.Fatalf("signup without CSRF header: %d", code)
	}
	for _, bad := range []string{`{"handle":"NASA","password":"long enough pw"}`, `{"handle":"a!","password":"long enough pw"}`, `{"handle":"ann","password":"short"}`} {
		if code, _ := a.do("POST", "/api/signup", bad, true); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, m := a.do("POST", "/api/signup", `{"handle":"Ann","password":"correct horse","adult":true,"terms":true}`, true); code != 200 || m["user"].(map[string]any)["handle"] != "ann" {
		t.Fatalf("signup %d %v", code, m)
	}
	if code, _ := newClient(t, ts).do("POST", "/api/signup", `{"handle":"ann","password":"correct horse 2","adult":true,"terms":true}`, true); code != 409 {
		t.Errorf("duplicate handle: %d", code)
	}
	if _, m := a.do("GET", "/api/me", "", false); m["user"] == nil {
		t.Fatal("not signed in after signup")
	}

	// post, with a remix chain
	code, m := a.do("POST", "/api/posts", `{"key":"k1","params":{"ex":0.5},"title":"  Deep \u0007field  "}`, true)
	if code != 200 {
		t.Fatalf("post %d %v", code, m)
	}
	p := m["post"].(map[string]any)
	id := p["id"].(string)
	if p["title"] != "Deep field" || p["author"] != "ann" || p["label"] == "" || !p["mine"].(bool) {
		t.Errorf("post view %v", p)
	}
	for _, f := range []string{id + ".jpg", id + ".t.jpg"} {
		if _, err := os.Stat(filepath.Join(s.cfg.Dir, "img", f)); err != nil {
			t.Error(err)
		}
	}
	if code, _ := a.do("POST", "/api/posts", `{"key":"gone","params":{},"title":"x"}`, true); code != 400 {
		t.Errorf("evicted frame: %d", code)
	}

	b := newClient(t, ts)
	if code, _ := b.do("POST", "/api/posts/"+id+"/like", `{"on":true}`, true); code != 401 {
		t.Errorf("like logged out: %d", code)
	}
	b.do("POST", "/api/signup", `{"handle":"bob","password":"another pass","adult":true,"terms":true}`, true)
	_, m = b.do("POST", "/api/posts/"+id+"/like", `{"on":true}`, true)
	b.do("POST", "/api/posts/"+id+"/like", `{"on":true}`, true) // idempotent
	if l := m["post"].(map[string]any)["likes"]; l != 1.0 {
		t.Errorf("likes %v", l)
	}
	_, m = b.do("POST", "/api/posts", `{"key":"k1","params":{"ex":1},"title":"bluer","remixOf":"`+id+`"}`, true)
	rid := m["post"].(map[string]any)["id"].(string)
	if m["post"].(map[string]any)["remixOf"].(map[string]any)["author"] != "ann" {
		t.Errorf("remix ref %v", m["post"])
	}
	_, m = a.do("GET", "/api/posts/"+id, "", false)
	if m["post"].(map[string]any)["remixes"] != 1.0 || len(m["remixes"].([]any)) != 1 {
		t.Errorf("remix count %v", m)
	}

	// feeds: newest first; top by likes; per user
	_, m = a.do("GET", "/api/feed", "", false)
	if ps := m["posts"].([]any); len(ps) != 2 || ps[0].(map[string]any)["id"] != rid {
		t.Errorf("new feed %v", m)
	}
	_, m = a.do("GET", "/api/feed?sort=top", "", false)
	if m["posts"].([]any)[0].(map[string]any)["id"] != id {
		t.Errorf("top feed %v", m)
	}
	_, m = a.do("GET", "/api/feed?user=bob", "", false)
	if len(m["posts"].([]any)) != 1 || m["user"].(map[string]any)["handle"] != "bob" {
		t.Errorf("user feed %v", m)
	}

	// profile: name and bio, line breaks kept, control characters dropped
	if _, m := a.do("POST", "/api/profile", `{"name":"Ann \u0007Lee","bio":"line one\nline two\n\n\n\n\nsix"}`, true); m["user"].(map[string]any)["bio"] != "line one\nline two" || m["user"].(map[string]any)["name"] != "Ann Lee" {
		t.Errorf("profile %v", m)
	}
	if code, _ := b.do("POST", "/api/profile", `{"bio":"x"}`, false); code != 403 {
		t.Errorf("profile without CSRF header: %d", code)
	}
	if _, m := a.do("GET", "/api/feed?user=ann", "", false); m["user"].(map[string]any)["likes"] != 1.0 {
		t.Errorf("likes received %v", m["user"])
	}

	// sky map: newest post per region
	_, m = a.do("GET", "/api/sky/synth-deep", "", false)
	if c := m["regions"].(map[string]any)["mosaic"].(map[string]any); c["n"] != 2.0 || c["post"].(map[string]any)["id"] != rid {
		t.Errorf("sky %v", m)
	}
	if _, m = a.do("GET", "/api/sky/none", "", false); len(m["regions"].(map[string]any)) != 0 {
		t.Errorf("empty sky %v", m)
	}

	// delete: only the owner (or admin); others then can't see it; restore undoes
	if code, _ := b.do("DELETE", "/api/posts/"+id, "", true); code != 403 {
		t.Errorf("bob deleting ann's post: %d", code)
	}
	if code, _ := a.do("DELETE", "/api/posts/"+id, "", true); code != 200 {
		t.Errorf("delete %d", code)
	}
	if code, _ := b.do("GET", "/api/posts/"+id, "", false); code != 404 {
		t.Errorf("deleted visible to others: %d", code)
	}
	if resp, _ := http.Get(ts.URL + "/img/" + id + ".jpg"); resp.StatusCode != 404 {
		t.Errorf("deleted image served: %d", resp.StatusCode)
	}
	a.do("POST", "/api/posts/"+id+"/restore", "", true)
	if resp, _ := http.Get(ts.URL + "/img/" + id + ".jpg"); resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Errorf("restored image: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// link previews on post pages
	resp, _ := http.Get(ts.URL + "/p/" + id)
	var body strings.Builder
	buf := make([]byte, 4096)
	n, _ := resp.Body.Read(buf)
	body.Write(buf[:n])
	if !strings.Contains(body.String(), `og:image" content="http://`) || !strings.Contains(body.String(), "Deep field · @ann") {
		t.Errorf("og tags: %s", body.String())
	}
}

func TestLoginLimitsAndPassword(t *testing.T) {
	s, ts := setup(t)
	a := newClient(t, ts)
	a.do("POST", "/api/signup", `{"handle":"cat","password":"first password","adult":true,"terms":true}`, true)
	other := newClient(t, ts)
	if code, _ := other.do("POST", "/api/login", `{"handle":"cat","password":"first password"}`, true); code != 200 {
		t.Fatal("login", code)
	}
	// changing the password signs out other devices but keeps this one
	if code, m := a.do("POST", "/api/password", `{"current":"first password","new":"second password"}`, true); code != 200 {
		t.Fatal(m)
	}
	if _, m := other.do("GET", "/api/me", "", false); m["user"] != nil {
		t.Error("old session still valid after password change")
	}
	if _, m := a.do("GET", "/api/me", "", false); m["user"] == nil {
		t.Error("this device signed out")
	}
	// 5 wrong passwords lock the handle, even with the right one after
	x := newClient(t, ts)
	for range 5 {
		if code, _ := x.do("POST", "/api/login", `{"handle":"cat","password":"wrong wrong"}`, true); code != 401 {
			t.Fatal("wrong password accepted", code)
		}
	}
	if code, _ := x.do("POST", "/api/login", `{"handle":"cat","password":"second password"}`, true); code != 429 {
		t.Errorf("not locked: %d", code)
	}
	// the admin account was bootstrapped and can reset a password
	adm := newClient(t, ts)
	if code, _ := adm.do("POST", "/api/login", `{"handle":"boss","password":"boss-password-1"}`, true); code != 200 {
		t.Fatal("admin login", code)
	}
	_, m := adm.do("POST", "/api/admin/reset", `{"handle":"cat"}`, true)
	if pw, _ := m["password"].(string); len(pw) < 12 {
		t.Errorf("reset %v", m)
	}
	if code, _ := a.do("POST", "/api/admin/reset", `{"handle":"boss"}`, true); code != 403 {
		t.Errorf("non-admin reset: %d", code)
	}
	// a forged cookie is ignored
	if _, ok := s.verify("eyJ1IjoieCIsImciOjAsImUiOjk5OTk5OTk5OTl9.AAAA"); ok {
		t.Error("forged cookie accepted")
	}
	if !errors.Is(ErrNotLoaded, ErrNotLoaded) {
		t.Fatal()
	}
}

func TestCommentsFollowsActivity(t *testing.T) {
	_, ts := setup(t)
	a, b := newClient(t, ts), newClient(t, ts)
	a.do("POST", "/api/signup", `{"handle":"ann","password":"correct horse","adult":true,"terms":true}`, true)
	b.do("POST", "/api/signup", `{"handle":"bob","password":"another pass","adult":true,"terms":true}`, true)
	_, m := a.do("POST", "/api/posts", `{"key":"k1","params":{"ex":0.5},"title":"Orion"}`, true)
	id := m["post"].(map[string]any)["id"].(string)

	// comments: logged out is refused, empty is refused, the count shows on the post
	if code, _ := newClient(t, ts).do("POST", "/api/posts/"+id+"/comments", `{"text":"hi"}`, true); code != 401 {
		t.Errorf("comment logged out: %d", code)
	}
	if code, _ := b.do("POST", "/api/posts/"+id+"/comments", `{"text":"   "}`, true); code != 400 {
		t.Errorf("empty comment: %d", code)
	}
	_, m = b.do("POST", "/api/posts/"+id+"/comments", `{"text":"  that red!  "}`, true)
	cid := m["comment"].(map[string]any)["id"].(string)
	if m["comment"].(map[string]any)["text"] != "that red!" {
		t.Errorf("comment %v", m)
	}
	_, m = a.do("GET", "/api/posts/"+id+"/comments", "", false)
	if c := m["comments"].([]any); len(c) != 1 || !c[0].(map[string]any)["canDelete"].(bool) {
		t.Errorf("post owner should see and be able to delete the comment: %v", m)
	}
	_, m = a.do("GET", "/api/posts/"+id, "", false)
	if m["post"].(map[string]any)["comments"] != 1.0 {
		t.Errorf("comment count %v", m["post"])
	}

	// follow: counts, following feed, can't follow yourself
	if code, _ := b.do("POST", "/api/follow/bob", `{"on":true}`, true); code != 400 {
		t.Errorf("self follow: %d", code)
	}
	_, m = b.do("POST", "/api/follow/ann", `{"on":true}`, true)
	if m["followers"] != 1.0 {
		t.Errorf("followers %v", m)
	}
	_, m = b.do("GET", "/api/feed?sort=following", "", false)
	if p := m["posts"].([]any); len(p) != 1 {
		t.Errorf("following feed %v", m)
	}
	_, m = b.do("GET", "/api/feed?user=ann", "", false)
	if u := m["user"].(map[string]any); u["followed"] != true || u["followers"] != 1.0 {
		t.Errorf("profile follow state %v", u)
	}
	if code, _ := newClient(t, ts).do("GET", "/api/feed?sort=following", "", false); code != 401 {
		t.Errorf("following feed logged out: %d", code)
	}

	// activity: ann sees the like, comment and follow from bob, newest first; reading clears unread
	b.do("POST", "/api/posts/"+id+"/like", `{"on":true}`, true)
	b.do("POST", "/api/posts/"+id+"/like", `{"on":false}`, true)
	b.do("POST", "/api/posts/"+id+"/like", `{"on":true}`, true) // one event, not two
	_, m = a.do("GET", "/api/activity", "", false)
	ev := m["events"].([]any)
	if len(ev) != 3 || m["unread"] != 3.0 || ev[0].(map[string]any)["kind"] != "like" {
		t.Errorf("activity %v", m)
	}
	if _, me := a.do("GET", "/api/me", "", false); me["user"].(map[string]any)["unread"] != 3.0 {
		t.Errorf("unread in /api/me %v", me)
	}
	a.do("POST", "/api/activity/seen", `{}`, true)
	if _, m = a.do("GET", "/api/activity", "", false); m["unread"] != 0.0 {
		t.Errorf("unread after seen %v", m["unread"])
	}
	_, m = b.do("GET", "/api/activity", "", false)
	if len(m["events"].([]any)) != 0 {
		t.Errorf("bob's own actions are not his activity: %v", m)
	}

	// delete a comment, then undo it
	if code, _ := a.do("DELETE", "/api/comments/"+cid, "", true); code != 200 {
		t.Errorf("owner deletes comment: %d", code)
	}
	if _, m = a.do("GET", "/api/posts/"+id+"/comments", "", false); len(m["comments"].([]any)) != 0 {
		t.Errorf("deleted comment still listed")
	}
	b.do("DELETE", "/api/comments/"+cid+"?undo=1", "", true)
	if _, m = a.do("GET", "/api/posts/"+id+"/comments", "", false); len(m["comments"].([]any)) != 1 {
		t.Errorf("undo did not restore the comment")
	}
}

func TestFeedSearch(t *testing.T) {
	_, ts := setup(t)
	a := newClient(t, ts)
	a.do("POST", "/api/signup", `{"handle":"ann","password":"correct horse","adult":true,"terms":true}`, true)
	a.do("POST", "/api/posts", `{"key":"k1","params":{},"title":"Blue curtain"}`, true)
	a.do("POST", "/api/posts", `{"key":"k1","params":{},"title":"Red dust"}`, true)
	for q, want := range map[string]int{"": 2, "blue": 1, "BLUE curtain": 1, "@ann": 2, "deep field": 2, "blue dust": 0, "nothing": 0} {
		_, m := a.do("GET", "/api/feed?q="+strings.ReplaceAll(q, " ", "+"), "", false)
		ps, ok := m["posts"].([]any)
		if !ok || len(ps) != want {
			t.Errorf("q=%q: %d posts, want %d (%v)", q, len(ps), want, m["posts"])
		}
		if _, ok := m["targets"].([]any); !ok {
			t.Errorf("q=%q: targets is not a list: %v", q, m["targets"])
		}
	}
}
