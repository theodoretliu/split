package server

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/theodoretliu/split/internal/db"
)

// newSplit (GET / and GET /splits) serves the editor for a new split, which the
// SPA saves on its first edit, so visits that never edit (including crawlers)
// write nothing. With ?q= (an import link) it creates the split from the
// imported data right away and redirects to it.
func (s *Server) newSplit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		s.serveIndex(w)
		return
	}
	data, err := decodeImport(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := s.create(r, data)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/splits/"+id, http.StatusFound)
}

// splitPage (GET /splits/{id} and /splits/{id}/view) serves the SPA, or
// redirects home if there's no such split.
func (s *Server) splitPage(w http.ResponseWriter, r *http.Request) {
	_, err := s.queries.GetSplit(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Redirect(w, r, "/", http.StatusFound)
	case err != nil:
		s.serverError(w, r, err)
	default:
		s.serveIndex(w)
	}
}

func (s *Server) serveIndex(w http.ResponseWriter) {
	if s.index == nil {
		http.Error(w, "frontend not built", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(s.index)
}

// createSplit (POST /api/splits) creates a split and returns its id. The body
// may be {"data": ...} with its initial contents; it is otherwise empty.
func (s *Server) createSplit(w http.ResponseWriter, r *http.Request) {
	data, ok := readData(w, r, false)
	if !ok {
		return
	}
	if data == "" {
		data = "{}"
	}
	id, err := s.create(r, data)
	if err != nil {
		s.apiServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) create(r *http.Request, data string) (string, error) {
	id := newID()
	err := s.queries.CreateSplit(r.Context(), db.CreateSplitParams{ID: id, UserID: userID(r), Data: data})
	return id, err
}

// getSplit (GET /api/splits/{id}) returns the split and whether the requester
// may edit it.
func (s *Server) getSplit(w http.ResponseWriter, r *http.Request) {
	split, ok := s.loadSplit(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID       string          `json:"id"`
		Data     json.RawMessage `json:"data"`
		ReadOnly bool            `json:"read_only"`
	}{split.ID, json.RawMessage(split.Data), split.UserID != userID(r)})
}

// updateSplit (PUT /api/splits/{id}) replaces the split's data. Only the
// browser that created the split may update it.
func (s *Server) updateSplit(w http.ResponseWriter, r *http.Request) {
	split, ok := s.loadSplit(w, r)
	if !ok {
		return
	}
	if split.UserID != userID(r) {
		apiError(w, http.StatusForbidden, "only the creator of this split can edit it")
		return
	}

	data, ok := readData(w, r, true)
	if !ok {
		return
	}
	if err := s.queries.UpdateSplitData(r.Context(), db.UpdateSplitDataParams{ID: split.ID, Data: data}); err != nil {
		s.apiServerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// readData reads a {"data": <object>} request body and returns the object as
// JSON text, writing a 400 itself if the body is malformed. An empty body
// yields "" unless required is set.
func readData(w http.ResponseWriter, r *http.Request, required bool) (string, bool) {
	var body struct {
		Data json.RawMessage `json:"data"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	err := json.NewDecoder(r.Body).Decode(&body)
	if errors.Is(err, io.EOF) && !required {
		return "", true
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, "invalid JSON body")
		return "", false
	}
	if len(body.Data) == 0 || bytes.Equal(body.Data, []byte("null")) {
		if !required {
			return "", true
		}
		apiError(w, http.StatusBadRequest, `body must have a "data" field`)
		return "", false
	}
	if body.Data[0] != '{' {
		apiError(w, http.StatusBadRequest, `"data" must be an object`)
		return "", false
	}
	return string(body.Data), true
}

// loadSplit fetches the {id} split for an API handler, writing the error
// response itself if it can't.
func (s *Server) loadSplit(w http.ResponseWriter, r *http.Request) (db.GetSplitRow, bool) {
	split, err := s.queries.GetSplit(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, sql.ErrNoRows) {
		apiError(w, http.StatusNotFound, "split not found")
		return split, false
	}
	if err != nil {
		s.apiServerError(w, r, err)
		return split, false
	}
	return split, true
}

func (s *Server) apiServerError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apiError(w, http.StatusInternalServerError, "internal server error")
}

// apiError writes {"error": msg}.
func apiError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// newID returns a random (version 4) UUID, the id format the Rails app used.
func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
