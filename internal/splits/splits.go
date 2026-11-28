// Package splits creates, reads and updates splits and decides who may edit
// them. The HTTP API and the MCP server both go through it.
//
// A split may be edited by the browser that created it (its user_id matches
// the browser's signed user_id cookie) or, for a split created with
// CreateWithToken, by whoever holds its edit token.
package splits

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/theodoretliu/split/internal/db"
)

var (
	ErrNotFound    = errors.New("split not found")
	ErrForbidden   = errors.New("not allowed to edit this split")
	ErrInvalidData = errors.New("split data must be a JSON object")
)

// tokenOwner is the user_id of splits created with an edit token. Browser
// user ids are random UUIDs, so no browser can edit these.
const tokenOwner = "token"

type Split struct {
	ID     string
	UserID string
	Data   string // JSON object, the shape the frontend saves (see Data)
}

// EditableBy reports whether the browser with this user id may edit s.
func (s Split) EditableBy(userID string) bool { return s.UserID != tokenOwner && s.UserID == userID }

type Service struct {
	db *sql.DB
	q  *db.Queries
}

func New(conn *sql.DB) *Service { return &Service{db: conn, q: db.New(conn)} }

func (s *Service) Get(ctx context.Context, id string) (Split, error) {
	row, err := s.q.GetSplit(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Split{}, ErrNotFound
	}
	if err != nil {
		return Split{}, err
	}
	return Split{ID: row.ID, UserID: row.UserID, Data: row.Data}, nil
}

// Create creates a split owned by the browser with userID.
func (s *Service) Create(ctx context.Context, userID, data string) (string, error) {
	if err := checkData(data); err != nil {
		return "", err
	}
	id := NewID()
	return id, s.q.CreateSplit(ctx, db.CreateSplitParams{ID: id, UserID: userID, Data: data})
}

// CreateWithToken creates a split that only the returned token can edit.
func (s *Service) CreateWithToken(ctx context.Context, data string) (id, token string, err error) {
	if err := checkData(data); err != nil {
		return "", "", err
	}
	id, token = NewID(), newToken()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	if err := q.CreateSplit(ctx, db.CreateSplitParams{ID: id, UserID: tokenOwner, Data: data}); err != nil {
		return "", "", err
	}
	if err := q.CreateSplitEditToken(ctx, db.CreateSplitEditTokenParams{TokenHash: hashToken(token), SplitID: id}); err != nil {
		return "", "", err
	}
	return id, token, tx.Commit()
}

// UpdateAsUser replaces the split's data if the browser with userID created it.
func (s *Service) UpdateAsUser(ctx context.Context, id, userID, data string) error {
	split, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if !split.EditableBy(userID) {
		return ErrForbidden
	}
	return s.update(ctx, id, data)
}

// UpdateWithToken replaces the split's data if token is its edit token.
func (s *Service) UpdateWithToken(ctx context.Context, id, token, data string) error {
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	ok, err := s.q.SplitEditTokenExists(ctx, db.SplitEditTokenExistsParams{SplitID: id, TokenHash: hashToken(token)})
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return s.update(ctx, id, data)
}

func (s *Service) update(ctx context.Context, id, data string) error {
	if err := checkData(data); err != nil {
		return err
	}
	return s.q.UpdateSplitData(ctx, db.UpdateSplitDataParams{ID: id, Data: data})
}

func checkData(data string) error {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(data), &obj) != nil || obj == nil {
		return ErrInvalidData
	}
	return nil
}

// NewID returns a random (version 4) UUID, the id format the Rails app used
// for splits and user ids.
func NewID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func newToken() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// hashToken is how tokens are stored. They're random 128-bit values, so a
// plain SHA-256 is enough (no salt or slow hash needed).
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
