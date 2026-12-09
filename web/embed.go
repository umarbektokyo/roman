// Package web holds the static frontend, embedded into the binary.
package web

import "embed"

// FS is the frontend: plain ES modules, no build step.
//
//go:embed *.html *.css *.js *.svg *.png *.jpg *.webmanifest fonts
var FS embed.FS
