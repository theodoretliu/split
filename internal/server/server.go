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
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/theodoretliu/split/internal/db"
	"github.com/theodoretliu/split/internal/signedcookie"
)

type Server struct {
	db      *sql.DB
	queries *db.Queries
	cookies *signedcookie.Signer
	static  fs.FS
	index   []byte // static's index.html, nil if the frontend wasn't built
	log     *slog.Logger
}

// New builds a Server. static is the built SPA (web.Dist()).
func New(conn *sql.DB, cookies *signedcookie.Signer, static fs.FS, log *slog.Logger) *Server {
	index, err := fs.ReadFile(static, "index.html")
	if err != nil {
		log.Warn("frontend not built; HTML pages will return 503 (run npm run build in web/)")
	}
	return &Server{db: conn, queries: db.New(conn), cookies: cookies, static: static, index: index, log: log}
}

func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RealIP, middleware.RequestID, middleware.Logger, middleware.Recoverer)

	r.Get("/healthz", s.healthz)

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

	// Pages. GET / and /splits create a split server-side so that shared
	// /?q= import links work without JavaScript running first.
	r.Group(func(r chi.Router) {
		r.Use(s.withUserID)
		r.Get("/", s.newSplit)
		r.Get("/splits", s.newSplit)
		r.Get("/splits/{id}", s.splitPage)
		r.Get("/splits/{id}/view", s.splitPage)
	})

	r.Handle("/assets/*", s.assets()) // a missing asset is a plain 404 (see notFound)
	r.NotFound(s.publicFile)
	return r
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
			userID = newID()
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
