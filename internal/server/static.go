package server

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// assets serves Vite's content-hashed build output, which never changes under
// a given name, so browsers and Cloudflare may cache it forever.
func (s *Server) assets() http.Handler {
	files := http.FileServerFS(s.static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") { // no directory listings
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		files.ServeHTTP(w, r)
	})
}

// publicFile serves the other top-level files in the build (favicon.ico,
// robots.txt, ...) and the static 404 page for anything else.
func (s *Server) publicFile(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		name != "" && name != "index.html" && !strings.HasPrefix(name, ".") && !strings.Contains(name, "/") {
		if info, err := fs.Stat(s.static, name); err == nil && !info.IsDir() {
			w.Header().Set("Cache-Control", "public, max-age=3600")
			http.ServeFileFS(w, r, s.static, name)
			return
		}
	}
	s.notFound(w, r)
}

// notFound serves the static 404 page (web/public/404.html).
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	page, err := fs.ReadFile(s.static, "404.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	w.Write(page)
}
