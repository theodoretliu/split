package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// onHost sends every request with the given Host header.
type onHost string

func (h onHost) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = string(h)
	return http.DefaultTransport.RoundTrip(r)
}

func mcpSession(t *testing.T, baseURL string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             baseURL + "/mcp",
		HTTPClient:           &http.Client{Transport: onHost(testOptions.MCPHost)},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// call calls a tool and returns its structured result, or the error text if
// the tool reported an error.
func call(t *testing.T, cs *mcp.ClientSession, tool string, args any) (splitResult, string) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		return splitResult{}, res.Content[0].(*mcp.TextContent).Text
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out splitResult
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out, ""
}

func mustCall(t *testing.T, cs *mcp.ClientSession, tool string, args any) splitResult {
	t.Helper()
	out, errText := call(t, cs, tool, args)
	if errText != "" {
		t.Fatalf("%s: %s", tool, errText)
	}
	return out
}

func owesMap(r splitResult) map[string]float64 {
	m := map[string]float64{}
	for _, o := range r.Owes {
		m[o.Name] = o.Amount
	}
	return m
}

var dinner = map[string]any{
	"description": "Dinner",
	"venmo":       "@alice",
	"splitters":   []string{"alice", "bob"},
	"items": []map[string]any{
		{"name": "Pizza", "price": 20, "splitters": []string{"alice", "bob"}},
		{"name": "Beer", "price": 10, "splitters": []string{"bob"}},
	},
	"total": 36,
}

func with(base map[string]any, kv ...any) map[string]any {
	m := map[string]any{}
	for k, v := range base {
		m[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestMCPInitializeAndListTools(t *testing.T) {
	ts := newTestServer(t)
	cs := mcpSession(t, ts.URL)
	if !strings.Contains(cs.InitializeResult().Instructions, "share_url") {
		t.Error("instructions don't mention share_url")
	}
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if got := strings.Join(names, ","); got != "create_split,get_split,update_split" {
		t.Errorf("tools = %s", got)
	}
	// The frontend here wasn't built with the MCP App card, so there's none.
	for _, tool := range tools.Tools {
		if tool.Meta != nil {
			t.Errorf("%s _meta = %v", tool.Name, tool.Meta)
		}
	}
}

func TestMCPOnlyOnItsHost(t *testing.T) {
	ts := newTestServer(t)
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`
	post := func(host string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(initialize))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := post("split.example"); got != http.StatusNotFound {
		t.Errorf("/mcp on the site's host = %d, want 404", got)
	}
	if got := post("MCP.split.example:443"); got != http.StatusOK {
		t.Errorf("/mcp on the MCP host = %d, want 200", got)
	}

	c := browser(t)
	c.Transport = onHost(testOptions.MCPHost)
	resp, _ := do(t, c, "GET", ts.URL+"/splits/abc/view?x=1", "")
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || loc != "https://split.example/splits/abc/view?x=1" {
		t.Errorf("site page on the MCP host = %d %q", resp.StatusCode, loc)
	}
	if resp, _ := do(t, c, "GET", ts.URL+"/healthz", ""); resp.StatusCode != http.StatusOK {
		t.Errorf("healthz on the MCP host = %d", resp.StatusCode)
	}
	if resp, _ := do(t, c, "POST", ts.URL+"/api/splits", "{}"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("API on the MCP host = %d, want 404", resp.StatusCode)
	}
}

func TestMCPCreateSplit(t *testing.T) {
	ts, conn := newTestServerDB(t)
	cs := mcpSession(t, ts.URL)

	res := mustCall(t, cs, "create_split", dinner)
	if res.EditToken == "" || res.SplitID == "" {
		t.Fatalf("missing id or token: %+v", res)
	}
	if want := "https://split.example/splits/" + res.SplitID + "/view"; res.ShareURL != want {
		t.Errorf("share_url = %q, want %q", res.ShareURL, want)
	}
	// Subtotal 30 scaled to 36: alice 10 -> 12, bob 20 -> 24.
	if got := owesMap(res); got["alice"] != 12 || got["bob"] != 24 {
		t.Errorf("owes = %v", got)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}

	// The frontend reads it in the shape it saves, read-only.
	c := browser(t)
	_, body := do(t, c, "GET", ts.URL+"/api/splits/"+res.SplitID, "")
	var got splitJSON
	json.Unmarshal([]byte(body), &got)
	if !got.ReadOnly {
		t.Error("MCP split is editable in a browser")
	}
	want := `{"venmo":"alice","description":"Dinner","splitters":["alice","bob"],"items":[{"name":"Pizza","price":20,"splitters":["alice","bob"]},{"name":"Beer","price":10,"splitters":["bob"]}],"total":36}`
	if string(got.Data) != want {
		t.Errorf("data = %s\nwant   %s", got.Data, want)
	}
	if resp, _ := do(t, c, "PUT", ts.URL+"/api/splits/"+res.SplitID, `{"data":{}}`); resp.StatusCode != http.StatusForbidden {
		t.Errorf("browser PUT = %d, want 403", resp.StatusCode)
	}

	// Only the token's hash is stored.
	var hash string
	if err := conn.QueryRow("SELECT token_hash FROM split_edit_tokens WHERE split_id = ?", res.SplitID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash == res.EditToken || len(hash) != 64 {
		t.Errorf("stored token_hash = %q", hash)
	}
}

func TestMCPUpdateSplit(t *testing.T) {
	ts := newTestServer(t)
	cs := mcpSession(t, ts.URL)
	a := mustCall(t, cs, "create_split", dinner)
	b := mustCall(t, cs, "create_split", dinner)

	update := with(dinner, "split_id", a.ShareURL, "edit_token", a.EditToken, "total", 45, "venmo", "")
	res := mustCall(t, cs, "update_split", update)
	if got := owesMap(res); got["alice"] != 15 || got["bob"] != 30 {
		t.Errorf("owes = %v", got)
	}
	if res.EditToken != "" {
		t.Error("update_split returned the edit token")
	}
	got := mustCall(t, cs, "get_split", map[string]any{"split_id": a.SplitID})
	if *got.Total != 45 || got.Venmo != "" {
		t.Errorf("after update: total %v venmo %q", *got.Total, got.Venmo)
	}

	for name, args := range map[string]map[string]any{
		"no token":            with(dinner, "split_id", a.SplitID, "edit_token", ""),
		"wrong token":         with(dinner, "split_id", a.SplitID, "edit_token", "nope"),
		"other split's token": with(dinner, "split_id", a.SplitID, "edit_token", b.EditToken),
	} {
		if _, e := call(t, cs, "update_split", args); !strings.Contains(e, "wrong edit_token") {
			t.Errorf("%s: error = %q", name, e)
		}
	}
	if _, e := call(t, cs, "update_split", with(dinner, "split_id", "nope", "edit_token", a.EditToken)); !strings.Contains(e, "no split") {
		t.Errorf("missing split: error = %q", e)
	}
}

func TestMCPCreateIncompleteSplit(t *testing.T) {
	ts := newTestServer(t)
	cs := mcpSession(t, ts.URL)
	// No total and an unassigned item are allowed, with warnings.
	res := mustCall(t, cs, "create_split", map[string]any{
		"description": "", "venmo": "", "splitters": []string{"a"},
		"items": []map[string]any{{"name": "Fries", "price": 5, "splitters": []string{}}},
	})
	if res.Total != nil || len(res.Owes) != 0 || len(res.Warnings) < 2 {
		t.Errorf("total %v owes %v warnings %v", res.Total, res.Owes, res.Warnings)
	}
}

func TestMCPValidatesInput(t *testing.T) {
	ts := newTestServer(t)
	cs := mcpSession(t, ts.URL)
	bad := with(dinner, "items", []map[string]any{{"name": "Wine", "price": 9, "splitters": []string{"zed"}}})
	if _, e := call(t, cs, "create_split", bad); !strings.Contains(e, `"zed" isn't one of the splitters`) {
		t.Errorf("unknown splitter: error = %q", e)
	}
	if _, e := call(t, cs, "create_split", with(dinner, "splitters", []string{"a", "a"})); !strings.Contains(e, "listed twice") {
		t.Errorf("duplicate splitter: error = %q", e)
	}
	if _, e := call(t, cs, "create_split", map[string]any{"items": []any{}}); e == "" {
		t.Error("missing required fields were accepted")
	}
}

func TestMCPCantUpdateBrowserSplits(t *testing.T) {
	ts := newTestServer(t)
	_, body := do(t, browser(t), "POST", ts.URL+"/api/splits", `{"data":{"splitters":["a"],"items":[{"name":"x","price":"5","unparsedPrice":"5","splitters":["a"]}],"total":6}}`)
	var created struct{ ID string }
	json.Unmarshal([]byte(body), &created)

	cs := mcpSession(t, ts.URL)
	got := mustCall(t, cs, "get_split", map[string]any{"split_id": created.ID})
	if got := owesMap(got); got["a"] != 6 {
		t.Errorf("owes = %v", got)
	}
	if _, e := call(t, cs, "update_split", with(dinner, "split_id", created.ID, "edit_token", "x")); !strings.Contains(e, "wrong edit_token") {
		t.Errorf("error = %q", e)
	}
}

func TestQRPage(t *testing.T) {
	ts := newTestServer(t)
	cs := mcpSession(t, ts.URL)
	res := mustCall(t, cs, "create_split", with(dinner, "description", "Tacos <3"))

	resp, body := do(t, http.DefaultClient, "GET", ts.URL+"/splits/"+res.SplitID+"/qr", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "<svg") || !strings.Contains(body, res.ShareURL) || !strings.Contains(body, "Tacos &lt;3") {
		t.Errorf("qr page: %d %.300s", resp.StatusCode, body)
	}
	resp, body = do(t, http.DefaultClient, "GET", ts.URL+"/splits/"+res.SplitID+"/qr.svg", "")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(body, "<svg") {
		t.Errorf("qr.svg: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp, _ = do(t, http.DefaultClient, "GET", ts.URL+"/splits/nope/qr", "")
	if resp.StatusCode != 404 {
		t.Errorf("missing split qr: %d", resp.StatusCode)
	}
}

const testCard = "<!doctype html><title>card</title>"

func mcpAppSession(t *testing.T) *mcp.ClientSession {
	static := testStatic()
	static["mcp-app.html"] = &fstest.MapFile{Data: []byte(testCard)}
	ts, _ := newTestServerFS(t, static)
	return mcpSession(t, ts.URL)
}

func TestMCPApp(t *testing.T) {
	cs := mcpAppSession(t)
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
		ui, _ := tool.Meta["ui"].(map[string]any)
		if tool.Name == "assign_item" || tool.Name == "assign_items" {
			// Only the card may call them.
			if fmt.Sprint(ui["visibility"]) != "[app]" || ui["resourceUri"] != nil {
				t.Errorf("%s _meta = %v", tool.Name, tool.Meta)
			}
		} else if ui["resourceUri"] != mcpAppURI || tool.Meta["ui/resourceUri"] != mcpAppURI {
			t.Errorf("%s _meta = %v", tool.Name, tool.Meta)
		}
	}
	if got := strings.Join(names, ","); got != "assign_item,assign_items,create_split,get_split,update_split" {
		t.Errorf("tools = %s", got)
	}

	// The card is served at its URI and at the URIs of earlier versions.
	for _, uri := range append([]string{mcpAppURI}, mcpAppOldURIs...) {
		read, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}
		c := read.Contents[0]
		if c.URI != uri || c.MIMEType != "text/html;profile=mcp-app" || c.Text != testCard {
			t.Errorf("%s: %s %s %.100s", uri, c.URI, c.MIMEType, c.Text)
		}
	}
}

func TestMCPAssignItem(t *testing.T) {
	cs := mcpAppSession(t)
	created := mustCall(t, cs, "create_split", dinner)
	// Pizza goes from alice and bob to just alice; Beer is untouched.
	res, errText := call(t, cs, "assign_item", map[string]any{
		"split_id": created.SplitID, "edit_token": created.EditToken,
		"item_index": 0, "item_name": "Pizza", "current_splitters": []string{"alice", "bob"}, "splitters": []string{"alice"},
	})
	if errText != "" {
		t.Fatal(errText)
	}
	if got := owesMap(res); got["alice"] != 24 || got["bob"] != 12 {
		t.Errorf("owes = %v", got)
	}
	got := mustCall(t, cs, "get_split", map[string]any{"split_id": created.SplitID})
	if len(got.Items) != 2 || got.Items[0].Name != "Pizza" || *got.Items[0].Price != 20 || fmt.Sprint(got.Items[0].Splitters) != "[alice]" ||
		got.Items[1].Name != "Beer" || *got.Items[1].Price != 10 || fmt.Sprint(got.Items[1].Splitters) != "[bob]" ||
		got.Description != "Dinner" || got.Venmo != "alice" || *got.Total != 36 {
		t.Errorf("after assign: %+v", got)
	}

	for _, tc := range []struct {
		index     int
		name      string
		current   []string
		splitters []string
		token     string
		want      string
	}{
		{1, "Pizza", []string{"alice"}, []string{"bob"}, created.EditToken, "has changed"}, // the card's item is out of date
		{5, "Pizza", []string{"alice"}, []string{"bob"}, created.EditToken, "has changed"}, // no such item
		// Someone else changed Pizza (to just alice) since the card loaded it.
		{0, "Pizza", []string{"alice", "bob"}, []string{"alice", "bob"}, created.EditToken, "has changed"},
		{0, "Pizza", []string{"alice"}, []string{"carol"}, created.EditToken, "isn't one of the splitters"},
		{0, "Pizza", []string{"alice"}, []string{"bob"}, "wrong", "wrong edit_token"},
	} {
		_, errText := call(t, cs, "assign_item", map[string]any{
			"split_id": created.SplitID, "edit_token": tc.token,
			"item_index": tc.index, "item_name": tc.name, "current_splitters": tc.current, "splitters": tc.splitters,
		})
		if !strings.Contains(errText, tc.want) {
			t.Errorf("assign(%d, %s, %v): error = %q, want %q", tc.index, tc.name, tc.splitters, errText, tc.want)
		}
	}
}

func TestMCPAssignItems(t *testing.T) {
	cs := mcpAppSession(t)
	created := mustCall(t, cs, "create_split", dinner)
	assign := func(changes ...map[string]any) (splitResult, string) {
		return call(t, cs, "assign_items", map[string]any{
			"split_id": created.SplitID, "edit_token": created.EditToken, "changes": changes,
		})
	}
	change := func(index int, name string, current, splitters []string) map[string]any {
		return map[string]any{"item_index": index, "item_name": name, "current_splitters": current, "splitters": splitters}
	}

	// Pizza goes to just alice and Beer to alice and bob, in one call.
	res, errText := assign(
		change(0, "Pizza", []string{"alice", "bob"}, []string{"alice"}),
		change(1, "Beer", []string{"bob"}, []string{"alice", "bob"}),
	)
	if errText != "" {
		t.Fatal(errText)
	}
	// alice 20+5, bob 5, scaled by 36/30.
	if got := owesMap(res); got["alice"] != 30 || got["bob"] != 6 {
		t.Errorf("owes = %v", got)
	}

	// If one change is out of date, none are made.
	for _, changes := range [][]map[string]any{
		{change(0, "Pizza", []string{"alice"}, []string{"bob"}), change(1, "Beer", []string{"bob"}, []string{"alice"})},
		{change(0, "Pizza", []string{"alice"}, []string{"bob"}), change(0, "Pizza", []string{"bob"}, []string{"alice"})},
		{},
	} {
		if _, errText := assign(changes...); errText == "" {
			t.Errorf("assign(%v) succeeded", changes)
		}
	}
	got := mustCall(t, cs, "get_split", map[string]any{"split_id": created.SplitID})
	if fmt.Sprint(got.Items[0].Splitters) != "[alice]" || fmt.Sprint(got.Items[1].Splitters) != "[alice bob]" {
		t.Errorf("after failed assigns: %+v", got.Items)
	}
}
