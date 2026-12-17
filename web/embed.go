// Package web holds the static frontend, embedded into the binary.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"regexp"
	"strings"
)

// FS is the frontend: plain ES modules, no build step.
//
//go:embed *.html *.css *.js *.svg *.png *.jpg *.webmanifest fonts wasm
var FS embed.FS

// Version changes whenever any frontend file changes. Pages and modules
// refer to scripts and stylesheets as name?v=Version, so a new deploy is
// picked up at once even where a proxy adds its own browser cache time.
var Version string

var versioned = map[string][]byte{}

var (
	htmlRef = regexp.MustCompile(`((?:src|href)="/?[A-Za-z0-9_./-]+\.(?:js|css))"`)
	jsRef   = regexp.MustCompile(`(from |import\()(['"])(\./[A-Za-z0-9_-]+\.js)(['"])`)
)

func init() {
	h := sha256.New()
	fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := FS.ReadFile(p)
			h.Write([]byte(p))
			h.Write(b)
		}
		return nil
	})
	Version = hex.EncodeToString(h.Sum(nil))[:10]
	entries, _ := fs.ReadDir(FS, ".")
	for _, e := range entries {
		n := e.Name()
		b, _ := FS.ReadFile(n)
		switch {
		case strings.HasSuffix(n, ".html"):
			versioned[n] = htmlRef.ReplaceAll(b, []byte(`$1?v=`+Version+`"`))
		case strings.HasSuffix(n, ".js"):
			versioned[n] = jsRef.ReplaceAll(b, []byte(`$1$2$3?v=`+Version+`$4`))
		}
	}
}

// File returns a frontend file, with its script and stylesheet references
// carrying the version.
func File(name string) ([]byte, error) {
	if b, ok := versioned[name]; ok {
		return b, nil
	}
	return FS.ReadFile(name)
}

// Rewritten reports whether File changes this file, so it must be served
// from File rather than straight from FS.
func Rewritten(name string) bool { _, ok := versioned[name]; return ok }
