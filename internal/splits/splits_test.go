package splits

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/theodoretliu/split/internal/db"
)

func newService(t *testing.T) *Service {
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "t.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return New(conn)
}

func TestEditAccess(t *testing.T) {
	s := newService(t)
	ctx := t.Context()

	userSplit, err := s.Create(ctx, "user-1", `{"a":1}`)
	if err != nil {
		t.Fatal(err)
	}
	tokenSplit, token, err := s.CreateWithToken(ctx, `{"b":1}`)
	if err != nil {
		t.Fatal(err)
	}
	_, otherToken, _ := s.CreateWithToken(ctx, `{}`)

	for _, c := range []struct {
		name string
		err  error
		want error
	}{
		{"creator", s.UpdateAsUser(ctx, userSplit, "user-1", `{}`), nil},
		{"other user", s.UpdateAsUser(ctx, userSplit, "user-2", `{}`), ErrForbidden},
		{"token on user split", s.UpdateWithToken(ctx, userSplit, token, `{}`), ErrForbidden},
		{"token", s.UpdateWithToken(ctx, tokenSplit, token, `{"c":1}`), nil},
		{"other split's token", s.UpdateWithToken(ctx, tokenSplit, otherToken, `{}`), ErrForbidden},
		{"empty token", s.UpdateWithToken(ctx, tokenSplit, "", `{}`), ErrForbidden},
		{"owner sentinel as user", s.UpdateAsUser(ctx, tokenSplit, tokenOwner, `{}`), ErrForbidden},
		{"missing split", s.UpdateWithToken(ctx, "nope", token, `{}`), ErrNotFound},
		{"not an object", s.UpdateWithToken(ctx, tokenSplit, token, `[1]`), ErrInvalidData},
	} {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, c.err, c.want)
		}
	}
	if got, _ := s.Get(ctx, tokenSplit); got.Data != `{"c":1}` {
		t.Errorf("token split data = %s", got.Data)
	}
}

func TestSummarize(t *testing.T) {
	d, _ := ParseData(`{"venmo":"v","splitters":["a","b","c"],"total":"33",
		"items":[{"name":"x","unparsedPrice":"10","price":99,"splitters":["a","b"]},{"name":"y","price":"20","splitters":["b"]},{"name":"z","price":5,"splitters":[]}]}`)
	sum := d.Summarize()
	if sum.Subtotal != 30 {
		t.Errorf("subtotal = %v", sum.Subtotal)
	}
	// a 5, b 25, scaled by 33/30.
	want := []Owe{{"a", 5.5}, {"b", 27.5}, {"c", 0}}
	for i, o := range sum.Owes {
		if o != want[i] {
			t.Errorf("owes = %v, want %v", sum.Owes, want)
			break
		}
	}
	if len(sum.Warnings) != 2 { // z unassigned, c on no item
		t.Errorf("warnings = %v", sum.Warnings)
	}
}
