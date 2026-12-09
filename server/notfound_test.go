package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/umarbektokyo/roman/core/source"
)

func TestNotFoundAndRedirects(t *testing.T) {
	ts := httptest.NewServer(New(&source.Images{Root: t.TempDir()}))
	defer ts.Close()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, tc := range []struct {
		path, loc, ctype string
		code             int
	}{
		{"/gallery", "/top", "", 301},
		{"/@ada", "/u/ada", "", 301},
		{"/no-such-page", "", "text/html; charset=utf-8", 404}, // the site's own page, not Go's plain text
		{"/api/no-such", "", "text/plain; charset=utf-8", 404},
		{"/tokens.css", "", "text/css; charset=utf-8", 200},
	} {
		r, err := c.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != tc.code || r.Header.Get("Location") != tc.loc || (tc.ctype != "" && r.Header.Get("Content-Type") != tc.ctype) {
			t.Errorf("%s: %d %q %q", tc.path, r.StatusCode, r.Header.Get("Location"), r.Header.Get("Content-Type"))
		}
	}
}
