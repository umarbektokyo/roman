package social

import (
	"fmt"
	"testing"
	"time"
)

func TestAccountGDPR(t *testing.T) {
	s, ts := setup(t)
	a, b, admin := newClient(t, ts), newClient(t, ts), newClient(t, ts)

	// consent is required: unticked boxes are refused
	for _, body := range []string{
		`{"handle":"ann","password":"correct horse","terms":true}`,
		`{"handle":"ann","password":"correct horse","adult":true}`,
	} {
		if code, _ := a.do("POST", "/api/signup", body, true); code != 400 {
			t.Errorf("signup without consent %s: %d", body, code)
		}
	}
	_, m := a.do("POST", "/api/signup", `{"handle":"ann","password":"correct horse","adult":true,"terms":true}`, true)
	codes := m["codes"].([]any)
	if len(codes) != recoveryCodes {
		t.Fatalf("got %d recovery codes", len(codes))
	}
	b.do("POST", "/api/signup", `{"handle":"bob","password":"another pass","adult":true,"terms":true}`, true)
	_, m = a.do("POST", "/api/posts", `{"key":"k1","params":{"ex":0.5},"title":"Orion"}`, true)
	id := m["post"].(map[string]any)["id"].(string)
	b.do("POST", "/api/posts/"+id+"/comments", `{"text":"lovely"}`, true)
	b.do("POST", "/api/follow/ann", `{"on":true}`, true)
	a.do("POST", "/api/posts/"+id+"/comments", `{"text":"thanks"}`, true)

	// recovery: a code resets the password once, in any spelling
	c0 := codes[0].(string)
	body := fmt.Sprintf(`{"handle":"ann","code":" %s ","password":"new password 1"}`, c0)
	if code, m := newClient(t, ts).do("POST", "/api/recover", body, true); code != 200 || m["codesLeft"].(float64) != recoveryCodes-1 {
		t.Errorf("recover: %d %v", code, m)
	}
	if code, _ := newClient(t, ts).do("POST", "/api/recover", body, true); code != 401 {
		t.Errorf("a used code worked again: %d", code)
	}
	if code, _ := a.do("GET", "/api/me/export", "", false); code != 401 {
		t.Errorf("old session survived a recovery reset: %d", code)
	}
	a.do("POST", "/api/login", `{"handle":"ann","password":"new password 1"}`, true)

	// export: everything, no secrets
	code, m := a.do("GET", "/api/me/export", "", false)
	if code != 200 || len(m["posts"].([]any)) != 1 || len(m["comments"].([]any)) != 1 || m["account"].(map[string]any)["recoveryCodesLeft"].(float64) != recoveryCodes-1 {
		t.Fatalf("export %d %v", code, m)
	}
	if _, ok := m["account"].(map[string]any)["hash"]; ok {
		t.Error("export leaks the password hash")
	}

	// delete: wrong password refused; then hidden at once, logged out, restorable by logging in
	if code, _ := a.do("POST", "/api/account/delete", `{"password":"nope"}`, true); code != 401 {
		t.Errorf("delete with wrong password: %d", code)
	}
	if code, _ := a.do("POST", "/api/account/delete", `{"password":"new password 1"}`, true); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := b.do("GET", "/api/posts/"+id, "", false); code != 404 {
		t.Errorf("post still visible after delete: %d", code)
	}
	if code, _ := b.do("GET", "/api/feed?user=ann", "", false); code != 404 {
		t.Errorf("profile still visible: %d", code)
	}
	if code, m := a.do("POST", "/api/login", `{"handle":"ann","password":"new password 1"}`, true); code != 200 || m["restored"] != true {
		t.Errorf("login did not cancel deletion: %d %v", code, m)
	}
	if code, _ := b.do("GET", "/api/posts/"+id, "", false); code != 200 {
		t.Errorf("post not back after cancel: %d", code)
	}

	// report and moderate: the author sees why, and cannot restore it
	if code, _ := b.do("POST", "/api/report", `{"kind":"post","target":"`+id+`","reason":"spam"}`, true); code != 200 {
		t.Errorf("report: %d", code)
	}
	admin.do("POST", "/api/login", `{"handle":"boss","password":"boss-password-1"}`, true)
	_, m = admin.do("GET", "/api/admin/reports", "", false)
	rs := m["reports"].([]any)
	if len(rs) != 1 {
		t.Fatalf("reports %v", m)
	}
	rid := rs[0].(map[string]any)["id"].(string)
	if code, _ := b.do("GET", "/api/admin/reports", "", false); code != 403 {
		t.Errorf("non-admin saw reports: %d", code)
	}
	admin.do("POST", "/api/admin/reports/"+rid, `{"action":"hidden","why":"advertising"}`, true)
	if _, m := a.do("GET", "/api/posts/"+id, "", false); m["post"].(map[string]any)["why"] != "advertising" {
		t.Errorf("author does not see why: %v", m)
	}
	if code, _ := a.do("POST", "/api/posts/"+id+"/restore", "", true); code != 403 {
		t.Errorf("author restored a moderated post: %d", code)
	}

	// purge after the grace period removes the account and what names it
	a.do("POST", "/api/account/delete", `{"password":"new password 1"}`, true)
	if n := s.purge(time.Now().Add(deleteGrace + time.Minute)); n != 1 {
		t.Fatalf("purged %d", n)
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	if s.st.userByHandle("ann") != nil || s.st.post(id) != nil || len(s.st.db.Comments) != 0 {
		t.Errorf("left behind: user %v post %v comments %d", s.st.userByHandle("ann") != nil, s.st.post(id) != nil, len(s.st.db.Comments))
	}
	if bob := s.st.userByHandle("bob"); len(bob.Following) != 0 {
		t.Errorf("bob still follows a removed account")
	}
	for _, e := range s.st.db.Events {
		if e.Target == "" || s.st.userByID(e.Actor) == nil || s.st.userByID(e.Target) == nil {
			t.Errorf("event names a removed account: %+v", e)
		}
	}
}
