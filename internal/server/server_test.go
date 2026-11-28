package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/theodoretliu/split/internal/db"
	"github.com/theodoretliu/split/internal/signedcookie"
)

var testOptions = Options{PublicURL: "https://split.example", MCPHost: "mcp.split.example"}

func newTestServer(t *testing.T) *httptest.Server {
	ts, _ := newTestServerDB(t)
	return ts
}

func newTestServerDB(t *testing.T) (*httptest.Server, *sql.DB) {
	return newTestServerFS(t, testStatic())
}

// testStatic stands in for the built frontend (web/dist).
func testStatic() fstest.MapFS {
	return fstest.MapFS{
		"index.html":         {Data: []byte("<div id=react></div>")},
		"404.html":           {Data: []byte("not found page")},
		"robots.txt":         {Data: []byte("User-agent: *")},
		"assets/index-ab.js": {Data: []byte("console.log(1)")},
	}
}

func newTestServerFS(t *testing.T, static fstest.MapFS) (*httptest.Server, *sql.DB) {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	cookies, _ := signedcookie.New([]byte("test-secret-test-secret-test-secret"))
	ts := httptest.NewServer(New(conn, cookies, static, slog.New(slog.DiscardHandler), testOptions).Routes())
	t.Cleanup(ts.Close)
	return ts, conn
}

func countSplits(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow("SELECT count(*) FROM splits").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// browser is a client with its own cookie jar that doesn't follow redirects.
func browser(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func do(t *testing.T, c *http.Client, method, url, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

type splitJSON struct {
	ID       string          `json:"id"`
	Data     json.RawMessage `json:"data"`
	ReadOnly bool            `json:"read_only"`
}

func getSplit(t *testing.T, c *http.Client, base, id string) splitJSON {
	t.Helper()
	resp, body := do(t, c, "GET", base+"/api/splits/"+id, "")
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/splits/%s = %d", id, resp.StatusCode)
	}
	var s splitJSON
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		t.Fatalf("decoding %q: %v", body, err)
	}
	return s
}

func TestSplitLifecycle(t *testing.T) {
	ts, conn := newTestServerDB(t)
	owner, stranger := browser(t), browser(t)

	// Visiting the home page serves the editor and sets the user cookie, but
	// writes nothing: the split is created by the SPA on its first edit.
	for _, p := range []string{"/", "/splits"} {
		resp, body := do(t, owner, "GET", ts.URL+p, "")
		if resp.StatusCode != 200 || !strings.Contains(body, "react") {
			t.Fatalf("GET %s = %d %q", p, resp.StatusCode, body)
		}
	}
	if n := countSplits(t, conn); n != 0 {
		t.Fatalf("visiting / created %d splits", n)
	}

	// The first edit creates the split with its data.
	resp, body := do(t, owner, "POST", ts.URL+"/api/splits", `{"data":{"splitters":["a"]}}`)
	var created struct{ ID string }
	json.Unmarshal([]byte(body), &created)
	if resp.StatusCode != http.StatusCreated || len(created.ID) != 36 {
		t.Fatalf("POST /api/splits = %d %q", resp.StatusCode, body)
	}
	if c := owner.Jar.Cookies(resp.Request.URL); len(c) != 1 || c[0].Name != "user_id" {
		t.Fatalf("cookies = %v", c)
	}
	id := created.ID
	if s := getSplit(t, owner, ts.URL, id); s.ReadOnly || string(s.Data) != `{"splitters":["a"]}` {
		t.Fatalf("owner sees %+v", s)
	}

	// The SPA is served for the split's pages, and 404s for unknown splits.
	for _, p := range []string{"/splits/" + id, "/splits/" + id + "/view"} {
		if resp, body := do(t, stranger, "GET", ts.URL+p, ""); resp.StatusCode != 200 || !strings.Contains(body, "react") {
			t.Errorf("GET %s = %d %q", p, resp.StatusCode, body)
		}
	}
	// Unknown split ids (including the old Rails /splits/{id}.json URL) go home.
	for _, p := range []string{"/splits/nope", "/splits/nope/view", "/splits/" + id + ".json"} {
		if resp, _ := do(t, owner, "GET", ts.URL+p, ""); resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
			t.Errorf("GET %s = %d -> %q, want a redirect home", p, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	for _, p := range []string{"/api/splits/nope", "/api/nope"} {
		resp, body := do(t, owner, "GET", ts.URL+p, "")
		if resp.StatusCode != 404 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || !strings.Contains(body, `"error"`) {
			t.Errorf("GET %s = %d %q, want a JSON 404", p, resp.StatusCode, body)
		}
	}

	if s := getSplit(t, stranger, ts.URL, id); !s.ReadOnly {
		t.Errorf("stranger sees read_only = false")
	}
	// A cookie carrying the owner's id without a valid signature isn't the owner.
	ownerCookie := owner.Jar.Cookies(resp.Request.URL)[0].Value
	ownerID, _, _ := strings.Cut(ownerCookie, ".")
	forger := browser(t)
	forger.Jar.SetCookies(resp.Request.URL, []*http.Cookie{{Name: "user_id", Value: ownerID + ".forged"}})
	if s := getSplit(t, forger, ts.URL, id); !s.ReadOnly {
		t.Errorf("forged cookie grants ownership")
	}

	// Only the owner may update.
	update := `{"data":{"venmo":"me","splitters":["a"],"items":[{"name":"x","price":3,"splitters":["a"]}],"total":3}}`
	if resp, _ := do(t, stranger, "PUT", ts.URL+"/api/splits/"+id, update); resp.StatusCode != http.StatusForbidden {
		t.Errorf("stranger PUT = %d, want 403", resp.StatusCode)
	}
	if resp, _ := do(t, owner, "PUT", ts.URL+"/api/splits/nope", update); resp.StatusCode != 404 {
		t.Errorf("PUT unknown = %d, want 404", resp.StatusCode)
	}
	if resp, _ := do(t, owner, "PUT", ts.URL+"/api/splits/"+id, update); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("owner PUT = %d, want 204", resp.StatusCode)
	}
	if s := getSplit(t, stranger, ts.URL, id); !strings.Contains(string(s.Data), `"venmo":"me"`) {
		t.Errorf("data after update = %s", s.Data)
	}
	if resp, _ := do(t, owner, "PUT", ts.URL+"/api/splits/"+id, `{"nodata":1}`); resp.StatusCode != 400 {
		t.Errorf("PUT without data = %d, want 400", resp.StatusCode)
	}

	// POST /api/splits with no body creates an empty split; bad data is rejected.
	resp, body = do(t, owner, "POST", ts.URL+"/api/splits", "")
	json.Unmarshal([]byte(body), &created)
	if resp.StatusCode != http.StatusCreated || len(created.ID) != 36 {
		t.Fatalf("POST /api/splits = %d %q", resp.StatusCode, body)
	}
	if s := getSplit(t, owner, ts.URL, created.ID); s.ReadOnly || string(s.Data) != "{}" {
		t.Errorf("empty POST created %+v", s)
	}
	for _, bad := range []string{`{"data":[1]}`, `{"data":"x"}`, `not json`} {
		if resp, _ := do(t, owner, "POST", ts.URL+"/api/splits", bad); resp.StatusCode != 400 {
			t.Errorf("POST %s = %d, want 400", bad, resp.StatusCode)
		}
	}
	if resp, _ := do(t, owner, "DELETE", ts.URL+"/api/splits/"+id, ""); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("DELETE = %d, want 405", resp.StatusCode)
	}
	if s := getSplit(t, owner, ts.URL, created.ID); s.ReadOnly {
		t.Errorf("creator can't edit POSTed split")
	}
}

func TestImport(t *testing.T) {
	ts := newTestServer(t)
	c := browser(t)
	q := base64.StdEncoding.EncodeToString([]byte(
		`{"total":30,"venmo":"v","description":"dinner","splitters":["alice","bob"],"data":[["Pizza",20,1,1],["Beer",10,0,1]]}`))

	// The '+' and '/' in q are deliberately left unescaped, as a hand-built link might.
	resp, _ := do(t, c, "GET", ts.URL+"/?q="+q, "")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("GET /?q= = %d", resp.StatusCode)
	}
	s := getSplit(t, c, ts.URL, strings.TrimPrefix(resp.Header.Get("Location"), "/splits/"))
	want := `{"total":30,"venmo":"v","description":"dinner","splitters":["alice","bob"],"items":[{"name":"Pizza","price":20,"splitters":["alice","bob"]},{"name":"Beer","price":10,"splitters":["bob"]}]}`
	if string(s.Data) != want {
		t.Errorf("imported data =\n%s\nwant\n%s", s.Data, want)
	}

	if resp, _ := do(t, c, "GET", ts.URL+"/splits?q=!!!", ""); resp.StatusCode != 400 {
		t.Errorf("bad q = %d, want 400", resp.StatusCode)
	}
}

func TestStatic(t *testing.T) {
	ts := newTestServer(t)
	c := browser(t)

	resp, body := do(t, c, "GET", ts.URL+"/assets/index-ab.js", "")
	if resp.StatusCode != 200 || body != "console.log(1)" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("asset = %d %q %q", resp.StatusCode, body, resp.Header.Get("Cache-Control"))
	}
	if resp, body := do(t, c, "GET", ts.URL+"/robots.txt", ""); resp.StatusCode != 200 || body != "User-agent: *" {
		t.Errorf("robots.txt = %d %q", resp.StatusCode, body)
	}
	// Only unknown split ids redirect home (TestSplitLifecycle); everything
	// else unknown gets the static 404 page.
	for _, p := range []string{"/nope", "/some/deep/page", "/index.html", "/apple-touch-icon-120x120.png", "/wp-login.php"} {
		if resp, body := do(t, c, "GET", ts.URL+p, ""); resp.StatusCode != 404 || body != "not found page" {
			t.Errorf("GET %s = %d %q, want the 404 page", p, resp.StatusCode, body)
		}
	}
	for _, p := range []string{"/assets/missing.js", "/assets/"} {
		if resp, _ := do(t, c, "GET", ts.URL+p, ""); resp.StatusCode != 404 {
			t.Errorf("GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
	if resp, _ := do(t, c, "POST", ts.URL+"/nope", ""); resp.StatusCode != 404 {
		t.Errorf("POST /nope = %d, want 404", resp.StatusCode)
	}
	if resp, _ := do(t, c, "GET", ts.URL+"/healthz", ""); resp.StatusCode != 200 {
		t.Errorf("healthz = %d", resp.StatusCode)
	}
}
