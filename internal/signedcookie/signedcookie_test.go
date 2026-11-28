package signedcookie

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var key = []byte("0123456789abcdef0123456789abcdef")

// roundTrip sets c with s and returns a request carrying what the browser would send back.
func roundTrip(s *Signer, c *http.Cookie) *http.Request {
	rec := httptest.NewRecorder()
	s.Set(rec, c)
	req := httptest.NewRequest("GET", "/", nil)
	for _, sc := range rec.Result().Cookies() {
		req.AddCookie(sc)
	}
	return req
}

func TestRoundTrip(t *testing.T) {
	s, _ := New(key)
	got, err := s.Get(roundTrip(s, &http.Cookie{Name: "user_id", Value: "abc-123"}), "user_id")
	if err != nil || got != "abc-123" {
		t.Fatalf("Get = %q, %v", got, err)
	}
}

func TestRejects(t *testing.T) {
	s, _ := New(key)
	other, _ := New([]byte(strings.Repeat("x", 32)))
	req := roundTrip(s, &http.Cookie{Name: "user_id", Value: "abc-123"})
	signed, _ := req.Cookie("user_id")

	if _, err := other.Get(req, "user_id"); !errors.Is(err, ErrInvalid) {
		t.Errorf("wrong key: err = %v", err)
	}

	// The same signed value presented under another cookie name.
	renamed := httptest.NewRequest("GET", "/", nil)
	renamed.AddCookie(&http.Cookie{Name: "other", Value: signed.Value})
	if _, err := s.Get(renamed, "other"); !errors.Is(err, ErrInvalid) {
		t.Errorf("renamed cookie: err = %v", err)
	}

	_, sig, _ := strings.Cut(signed.Value, ".")
	for _, v := range []string{"abc-123", "abc-124." + sig, "abc-123.", "." + sig, ""} {
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(&http.Cookie{Name: "user_id", Value: v})
		if _, err := s.Get(r, "user_id"); !errors.Is(err, ErrInvalid) {
			t.Errorf("Get(%q): err = %v, want ErrInvalid", v, err)
		}
	}

	if _, err := s.Get(httptest.NewRequest("GET", "/", nil), "user_id"); !errors.Is(err, http.ErrNoCookie) {
		t.Errorf("missing cookie: err = %v", err)
	}
	if _, err := New([]byte("short")); err == nil {
		t.Error("New accepted a short key")
	}
}
