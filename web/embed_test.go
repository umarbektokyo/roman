package web

import (
	"strings"
	"testing"
)

func TestVersionedRefs(t *testing.T) {
	if len(Version) != 10 {
		t.Fatalf("version %q", Version)
	}
	v := "?v=" + Version
	for name, want := range map[string][]string{
		"feed.html":  {`href="/tokens.css` + v + `"`, `href="/feed.css` + v + `"`, `src="/feed.js` + v + `"`},
		"index.html": {`href="tokens.css` + v + `"`, `src="app.js` + v + `"`},
		"feed.js":    {`from './avatar.js` + v + `'`, `from './account.js` + v + `'`},
	} {
		b, err := File(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s: missing %s", name, w)
			}
		}
	}
	for _, name := range []string{"intro.js", "feed.js"} {
		b, _ := File(name)
		if strings.Contains(string(b), ".js')") {
			t.Errorf("%s: a dynamic import is not versioned", name)
		}
	}
}
