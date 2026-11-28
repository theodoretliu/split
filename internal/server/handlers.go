package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/theodoretliu/split/internal/splits"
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
	id, err := s.splits.Create(r.Context(), userID(r), data)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/splits/"+id, http.StatusFound)
}

// splitPage (GET /splits/{id} and /splits/{id}/view) serves the SPA, or
// redirects home if there's no such split.
func (s *Server) splitPage(w http.ResponseWriter, r *http.Request) {
	_, err := s.splits.Get(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, splits.ErrNotFound):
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
	id, err := s.splits.Create(r.Context(), userID(r), data)
	if err != nil {
		s.apiServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// getSplit (GET /api/splits/{id}) returns the split and whether the requester
// may edit it.
func (s *Server) getSplit(w http.ResponseWriter, r *http.Request) {
	split, err := s.splits.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		s.apiServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID       string          `json:"id"`
		Data     json.RawMessage `json:"data"`
		ReadOnly bool            `json:"read_only"`
	}{split.ID, json.RawMessage(split.Data), !split.EditableBy(userID(r))})
}

// updateSplit (PUT /api/splits/{id}) replaces the split's data. Only the
// browser that created the split may update it.
func (s *Server) updateSplit(w http.ResponseWriter, r *http.Request) {
	// Check the split exists and is theirs before reading the body, so those
	// errors win over a malformed body. UpdateAsUser checks again.
	split, err := s.splits.Get(r.Context(), chi.URLParam(r, "id"))
	if err == nil && !split.EditableBy(userID(r)) {
		err = splits.ErrForbidden
	}
	if err != nil {
		s.apiServiceError(w, r, err)
		return
	}
	data, ok := readData(w, r, true)
	if !ok {
		return
	}
	if err := s.splits.UpdateAsUser(r.Context(), split.ID, userID(r), data); err != nil {
		s.apiServiceError(w, r, err)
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

// apiServiceError writes the API response for an error from the splits service.
func (s *Server) apiServiceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, splits.ErrNotFound):
		apiError(w, http.StatusNotFound, "split not found")
	case errors.Is(err, splits.ErrForbidden):
		apiError(w, http.StatusForbidden, "only the creator of this split can edit it")
	case errors.Is(err, splits.ErrInvalidData):
		apiError(w, http.StatusBadRequest, `"data" must be an object`)
	default:
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		apiError(w, http.StatusInternalServerError, "internal server error")
	}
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
