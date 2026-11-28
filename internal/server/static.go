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
// robots.txt, ...). Anything else that isn't found goes to notFound.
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

// notFound redirects page requests to the home page. Requests for what look
// like files (a missing icon, an old asset, /wp-login.php) get a plain 404
// instead, because the home page creates a new split on every visit.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && path.Ext(r.URL.Path) == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	http.NotFound(w, r)
}
