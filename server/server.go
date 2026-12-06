// Package server is the HTTP API and static file host.
package server

import (
	"io/fs"
	"net/http"

	"github.com/umarbektokyo/roman/web"
)

// Server serves the API and the embedded frontend.
type Server struct {
	mux     *http.ServeMux
	dataDir string
}

// New builds a server that caches data under dataDir.
func New(dataDir string) (*Server, error) {
	s := &Server{mux: http.NewServeMux(), dataDir: dataDir}
	static, _ := fs.Sub(web.FS, ".")
	s.mux.Handle("/", http.FileServerFS(static))
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }
