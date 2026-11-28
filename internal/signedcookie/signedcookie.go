// Package signedcookie sets and reads cookies whose values are signed with
// HMAC-SHA256, so a client can read but not forge or alter them.
//
// A signed value is "<value>.<base64url(HMAC(name + "=" + value))>". Binding
// the cookie name into the MAC stops a value signed for one cookie being
// replayed as another.
package signedcookie

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
)

// MinKeyLen is the shortest key New accepts (32 bytes = SHA-256's block of entropy).
const MinKeyLen = 32

var ErrInvalid = errors.New("signedcookie: invalid signature")

// Signer signs and verifies cookie values. It is safe for concurrent use.
type Signer struct {
	key []byte
}

func New(key []byte) (*Signer, error) {
	if len(key) < MinKeyLen {
		return nil, errors.New("signedcookie: key must be at least 32 bytes")
	}
	return &Signer{key: key}, nil
}

// Set writes c with its value signed. c.Value must not contain '.'.
func (s *Signer) Set(w http.ResponseWriter, c *http.Cookie) {
	signed := *c
	signed.Value = c.Value + "." + s.mac(c.Name, c.Value)
	http.SetCookie(w, &signed)
}

// Get returns the verified value of the named cookie. It returns
// http.ErrNoCookie if the cookie is absent and ErrInvalid if its signature
// doesn't check out.
func (s *Signer) Get(r *http.Request, name string) (string, error) {
	c, err := r.Cookie(name)
	if err != nil {
		return "", err
	}
	value, sig, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(s.mac(name, value))) {
		return "", ErrInvalid
	}
	return value, nil
}

func (s *Signer) mac(name, value string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(name + "=" + value))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
