// Package server is the HTTP API and SPA host for split.theodoretliu.com.
//
// The routes and responses match the Rails SplitsController this replaced, so
// the frontend (including tabs still running an older build) keeps working.
package server

import (
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/theodoretliu/split/internal/signedcookie"
	"github.com/theodoretliu/split/internal/splits"
)

type Server struct {
	db      *sql.DB
	splits  *splits.Service
	cookies *signedcookie.Signer
	static  fs.FS
	index   []byte // static's index.html, nil if the frontend wasn't built
	log     *slog.Logger

	opts Options
}

type Options struct {
	// PublicURL is the site's origin, e.g. https://split.theodoretliu.com,
	// for links the MCP tools hand out (their requests arrive on MCPHost, so
	// it can't come from the request).
	PublicURL string
	// MCPHost is the only host name /mcp is served on, and that host serves
	// nothing else. Empty serves /mcp on every host (for development).
	MCPHost string
}

// New builds a Server. static is the built SPA (web.Dist()).
func New(conn *sql.DB, cookies *signedcookie.Signer, static fs.FS, log *slog.Logger, opts Options) *Server {
	index, err := fs.ReadFile(static, "index.html")
	if err != nil {
		log.Warn("frontend not built; HTML pages will return 503 (run npm run build in web/)")
	}
	opts.PublicURL = strings.TrimSuffix(opts.PublicURL, "/")
	opts.MCPHost = normalizeHost(opts.MCPHost)
	return &Server{db: conn, splits: splits.New(conn), cookies: cookies, static: static, index: index, log: log, opts: opts}
}

// Routes serves the site, and the MCP server on its own host (Options.MCPHost).
func (s *Server) Routes() http.Handler {
	mcpHandler := s.mcpHandler()
	site := s.siteRoutes()
	if s.opts.MCPHost == "" {
		site.Handle("/mcp", mcpHandler)
		return site
	}

	// The MCP host serves /mcp and the health check; anything else (someone
	// opening it in a browser) goes to the site.
	mcpSite := chi.NewRouter()
	mcpSite.Use(middleware.RealIP, middleware.RequestID, middleware.Logger, middleware.Recoverer)
	mcpSite.Handle("/mcp", mcpHandler)
	mcpSite.Get("/healthz", s.healthz)
	mcpSite.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, s.opts.PublicURL+r.URL.RequestURI(), http.StatusFound)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if normalizeHost(r.Host) == s.opts.MCPHost {
			mcpSite.ServeHTTP(w, r)
		} else {
			site.ServeHTTP(w, r)
		}
	})
}

func (s *Server) siteRoutes() chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.RealIP, middleware.RequestID, middleware.Logger, middleware.Recoverer)

	r.Get("/healthz", s.healthz)

	// QR code of a split's share link (qr.go).
	r.Get("/splits/{id}/qr", s.qrPage)
	r.Get("/splits/{id}/qr.svg", s.qrSVG)

	// JSON API, used by the SPA.
	r.Route("/api", func(r chi.Router) {
		r.Use(s.withUserID)
		r.Post("/splits", s.createSplit)
		r.Get("/splits/{id}", s.getSplit)
		r.Put("/splits/{id}", s.updateSplit)
		r.NotFound(func(w http.ResponseWriter, r *http.Request) { apiError(w, http.StatusNotFound, "not found") })
		r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
			apiError(w, http.StatusMethodNotAllowed, "method not allowed")
		})
	})

	// Pages. GET / and /splits serve the editor for a new split (created on
	// its first edit); with ?q= they import a split server-side.
	r.Group(func(r chi.Router) {
		r.Use(s.withUserID)
		r.Get("/", s.newSplit)
		r.Get("/splits", s.newSplit)
		r.Get("/splits/{id}", s.splitPage)
		r.Get("/splits/{id}/view", s.splitPage)
	})

	r.Handle("/assets/*", s.assets())
	r.NotFound(s.publicFile)
	return r
}

// normalizeHost lowercases a Host header and drops any port and trailing dot.
func normalizeHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.db.PingContext(r.Context()); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

type userIDKey struct{}

const (
	userCookie    = "user_id"
	userCookieAge = 400 * 24 * time.Hour // the longest browsers will keep a cookie
)

// withUserID identifies the browser by a signed user_id cookie, issuing a new
// id if the cookie is missing or its signature is bad. Ownership of a split is
// just "your user_id created it". (Encrypted cookies left over from the Rails
// app fail verification, so those browsers get a fresh id.)
func (s *Server) withUserID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, err := s.cookies.Get(r, userCookie)
		if err != nil {
			userID = splits.NewID()
			s.cookies.Set(w, &http.Cookie{
				Name:     userCookie,
				Value:    userID,
				Path:     "/",
				MaxAge:   int(userCookieAge.Seconds()),
				HttpOnly: true,
				Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
				SameSite: http.SameSiteLaxMode,
			})
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userIDKey{}, userID)))
	})
}

func userID(r *http.Request) string { return r.Context().Value(userIDKey{}).(string) }
