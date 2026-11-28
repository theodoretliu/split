package server

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/theodoretliu/split/internal/db"
)

// newSplit (GET / and GET /splits) creates a split, optionally pre-filled from
// the ?q= import parameter, and redirects to it.
func (s *Server) newSplit(w http.ResponseWriter, r *http.Request) {
	data := "{}"
	if q := r.URL.Query().Get("q"); q != "" {
		imported, err := decodeImport(q)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data = imported
	}
	id, err := s.create(r, data)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/splits/"+id, http.StatusFound)
}

// createSplit (POST /splits) creates an empty split and returns its id.
func (s *Server) createSplit(w http.ResponseWriter, r *http.Request) {
	id, err := s.create(r, "{}")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (s *Server) create(r *http.Request, data string) (string, error) {
	id := newID()
	err := s.queries.CreateSplit(r.Context(), db.CreateSplitParams{ID: id, UserID: userID(r), Data: data})
	return id, err
}

// showSplitJSON (GET /splits/{id}.json) returns the split and whether the
// requester may edit it.
func (s *Server) showSplitJSON(w http.ResponseWriter, r *http.Request) {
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

// showSplitPage (GET /splits/{id} and /splits/{id}/view) serves the SPA.
func (s *Server) showSplitPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.loadSplit(w, r); !ok {
		return
	}
	if s.index == nil {
		http.Error(w, "frontend not built", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(s.index)
}

// updateSplit (PUT/PATCH /splits/{id}) replaces the split's data. Only the
// browser that created the split may update it.
func (s *Server) updateSplit(w http.ResponseWriter, r *http.Request) {
	split, ok := s.loadSplit(w, r)
	if !ok {
		return
	}
	if split.UserID != userID(r) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	var body struct {
		Data json.RawMessage `json:"data"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if len(body.Data) == 0 || bytes.Equal(body.Data, []byte("null")) {
		http.Error(w, `body must have a "data" field`, http.StatusBadRequest)
		return
	}

	if err := s.queries.UpdateSplitData(r.Context(), db.UpdateSplitDataParams{ID: split.ID, Data: string(body.Data)}); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// loadSplit fetches the {id} split, writing a 404 if there isn't one.
func (s *Server) loadSplit(w http.ResponseWriter, r *http.Request) (db.GetSplitRow, bool) {
	split, err := s.queries.GetSplit(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(http.StatusNotFound)
		return split, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return split, false
	}
	return split, true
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
