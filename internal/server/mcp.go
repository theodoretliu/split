package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/theodoretliu/split/internal/splits"
)

// The MCP endpoint (POST /mcp, served at mcp.split.theodoretliu.com/mcp) lets
// an AI assistant create a split, typically from a photo of a receipt, and
// hand back the share link. It exposes the same create/get/update as the JSON
// API, through the splits service. There is no auth: create_split returns an
// edit token, and update_split needs it.

const maxMCPBodyBytes = 1 << 20

// On hosts that support MCP Apps (https://modelcontextprotocol.io/extensions/apps),
// the tools' results also render in the chat as a card: the split's QR code,
// what each person owes, and its items, where the user can tap who had what.
// Each tool names the card's ui:// resource; the host shows it in an iframe and
// sends it the tool result. The card is a React app (web/src/mcp-app) that
// the frontend build inlines into one file, web/dist/mcp-app.html. It changes
// assignments through assign_items, a tool only the card can call.
const (
	mcpAppURI      = "ui://split/split-card-v3.html"
	mcpAppMIMEType = "text/html;profile=mcp-app"
	mcpAppFile     = "mcp-app.html"
)

// mcpAppOldURIs are earlier URIs of the card. Chats that already show a card
// may read them again, so they serve the current card too.
var mcpAppOldURIs = []string{"ui://split/split-card.html", "ui://split/split-card-v2.html"}

// mcpAppToolMeta links a tool to the card. "ui/resourceUri" is the older
// spelling, for hosts that predate _meta.ui.
var mcpAppToolMeta = mcp.Meta{
	"ui":             map[string]any{"resourceUri": mcpAppURI},
	"ui/resourceUri": mcpAppURI,
}

const mcpInstructions = `Split (split.theodoretliu.com) splits a bill between people and gives them a link that shows what each person owes, with a "Pay with Venmo" button.

Typical flow: the user shares a photo of a receipt and says who was there and who had what.
1. Read each line item and its price as printed (pre-tax), and the final amount actually paid (including tax and tip). If the user gives a tip percentage, work out the final amount yourself.
2. Call create_split with the people (splitters), the items (each listing everyone who shared it), the total, and, if known, the Venmo username of whoever paid and a short description (used as the Venmo note). Ask who had what if it isn't clear; an item with no splitters is left out of the split.
3. Give the user the share_url as a link and the qr_url ("open this and show the QR code to the table"). Give the share_url again whenever you change the split.

How the math works: tax, tip, fees and discounts are NOT items. Each person's share of the item prices is scaled so the shares add up to the total, so put tax and tip only in total. An item shared by several people is split evenly between them. Check the owes and warnings in each result.

To change a split, call update_split with its split_id and edit_token (both returned by create_split) and the complete new contents: it replaces everything, so resend every field, not just what changed. In some chats each result also shows as a card where the user can tap who had each item, so call get_split first and build on its result rather than on what you sent before. The split's page is read-only for everyone, so corrections can only be made with update_split.`

type splitInput struct {
	Description string      `json:"description" jsonschema:"short description, e.g. the restaurant; used as the Venmo payment note (may be empty)"`
	Venmo       string      `json:"venmo" jsonschema:"Venmo username of the person who paid, for the page's Pay with Venmo button (may be empty)"`
	Splitters   []string    `json:"splitters" jsonschema:"distinct names of the people splitting the bill"`
	Items       []itemInput `json:"items" jsonschema:"the receipt's line items, excluding tax, tip and totals"`
	Total       *float64    `json:"total,omitempty" jsonschema:"the final amount paid, including tax and tip"`
}

type itemInput struct {
	Name      string   `json:"name" jsonschema:"the item as printed on the receipt"`
	Price     float64  `json:"price" jsonschema:"the item's price before tax and tip (the line total if the line has a quantity)"`
	Splitters []string `json:"splitters" jsonschema:"names of everyone who shared this item, each one of the split's splitters"`
}

type updateSplitInput struct {
	SplitID   string `json:"split_id" jsonschema:"the split_id returned by create_split"`
	EditToken string `json:"edit_token" jsonschema:"the edit_token returned by create_split"`
	splitInput
}

type assignItemsInput struct {
	SplitID   string       `json:"split_id"`
	EditToken string       `json:"edit_token"`
	Changes   []assignment `json:"changes" jsonschema:"the items to change, each at most once"`
}

type assignment struct {
	ItemIndex int      `json:"item_index" jsonschema:"the item's position in items, from 0"`
	ItemName  string   `json:"item_name" jsonschema:"the item's name, to check that the split hasn't changed"`
	Current   []string `json:"current_splitters" jsonschema:"the item's splitters as the card last saw them, to check that no one else has changed them"`
	Splitters []string `json:"splitters" jsonschema:"everyone who shared the item"`
}

// assignItemInput is one change, as earlier cards (which hosts may have
// cached) send it to assign_item.
type assignItemInput struct {
	SplitID   string `json:"split_id"`
	EditToken string `json:"edit_token"`
	assignment
}

type getSplitInput struct {
	SplitID string `json:"split_id" jsonschema:"a split id, or a link to the split"`
}

// splitResult is what every tool returns: the split, what each person owes,
// and the links to share.
type splitResult struct {
	SplitID   string `json:"split_id"`
	EditToken string `json:"edit_token,omitempty" jsonschema:"returned only by create_split; update_split needs it"`
	ShareURL  string `json:"share_url" jsonschema:"the page to send everyone: each person picks their name and sees what they owe"`
	QRURL     string `json:"qr_url" jsonschema:"a page showing a QR code of share_url, for showing to people in person"`

	Description string       `json:"description"`
	Venmo       string       `json:"venmo"`
	Splitters   []string     `json:"splitters"`
	Items       []itemOutput `json:"items"`
	Total       *float64     `json:"total"`
	splits.Summary
	Message string `json:"message"`
}

type itemOutput struct {
	Name      string   `json:"name"`
	Price     *float64 `json:"price"`
	Splitters []string `json:"splitters"`
}

func (s *Server) mcpHandler() http.Handler {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:       "split",
		Title:      "Split",
		Version:    "1.0.0",
		WebsiteURL: s.opts.PublicURL,
	}, &mcp.ServerOptions{Instructions: mcpInstructions})

	// Without the card's build (go test, or go build before npm run build),
	// the tools don't link to a card.
	_, err := fs.Stat(s.static, mcpAppFile)
	hasApp := err == nil
	appMeta := func() mcp.Meta {
		if hasApp {
			return mcpAppToolMeta
		}
		return nil
	}

	no, yes := false, true
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "create_split",
		Title: "Create split",
		Description: "Create a split from a receipt: the people, the items (pre-tax prices, each with who shared it) and the " +
			"final total including tax and tip. Returns split_id and edit_token (needed for update_split) and the share_url " +
			"and qr_url to give the user.",
		Annotations: &mcp.ToolAnnotations{Title: "Create split", DestructiveHint: &no, OpenWorldHint: &yes},
		Meta:        appMeta(),
	}, s.toolCreateSplit)

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "update_split",
		Title: "Update split",
		Description: "Replace a split's contents. Takes the same fields as create_split plus its split_id and edit_token. " +
			"Anything left out is removed, so send the complete split, not just the changes. The user may have changed " +
			"who had what in the split's card in the chat, so call get_split first and start from its result.",
		Annotations: &mcp.ToolAnnotations{Title: "Update split", DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &yes},
		Meta:        appMeta(),
	}, s.toolUpdateSplit)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_split",
		Title:       "Get split",
		Description: "Look up a split's current contents and what each person owes.",
		Annotations: &mcp.ToolAnnotations{Title: "Get split", ReadOnlyHint: true, OpenWorldHint: &no},
		Meta:        appMeta(),
	}, s.toolGetSplit)

	if hasApp {
		// Hosts that support MCP Apps offer these to the card, not the model.
		// (Other clients list them like any tool; they need the edit token.)
		appOnly := mcp.Meta{"ui": map[string]any{"visibility": []string{"app"}}}
		mcp.AddTool(srv, &mcp.Tool{
			Name:  "assign_items",
			Title: "Assign items",
			Description: "Set who shared some of a split's items. Only the split's card calls this, when the user taps " +
				"names on items.",
			Annotations: &mcp.ToolAnnotations{Title: "Assign items", DestructiveHint: &no, IdempotentHint: true, OpenWorldHint: &no},
			Meta:        appOnly,
		}, s.toolAssignItems)
		mcp.AddTool(srv, &mcp.Tool{
			Name:  "assign_item",
			Title: "Assign item",
			Description: "Set who shared one item of a split. Only the split's card calls this, when the user taps " +
				"names on an item.",
			Annotations: &mcp.ToolAnnotations{Title: "Assign item", DestructiveHint: &no, IdempotentHint: true, OpenWorldHint: &no},
			Meta:        appOnly,
		}, s.toolAssignItem)

		for _, uri := range append([]string{mcpAppURI}, mcpAppOldURIs...) {
			srv.AddResource(&mcp.Resource{
				URI:         uri,
				Name:        "split-card",
				Title:       "Split",
				Description: "Shows a split's QR code and what each person owes, and lets the user assign its items",
				MIMEType:    mcpAppMIMEType,
				Meta:        mcp.Meta{"ui": map[string]any{"prefersBorder": true}},
			}, s.readMCPApp)
		}
	}

	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: maxMCPBodyBytes,
		// That guard is for MCP servers on a user's own machine. This one is
		// public and unauthenticated, so it protects nothing and would 403
		// requests a proxy forwards over loopback.
		DisableLocalhostProtection: true,
	})
}

func (s *Server) toolCreateSplit(ctx context.Context, _ *mcp.CallToolRequest, in splitInput) (*mcp.CallToolResult, splitResult, error) {
	d, data, err := in.toData()
	if err != nil {
		return nil, splitResult{}, err
	}
	id, token, err := s.splits.CreateWithToken(ctx, data)
	if err != nil {
		return nil, splitResult{}, s.toolError("create_split", err)
	}
	res := s.result(id, d)
	res.EditToken = token
	res.Message = fmt.Sprintf("Created the split. Share it: %s (QR code to show in person: %s). Keep split_id and edit_token to make changes.", res.ShareURL, res.QRURL)
	return nil, res, nil
}

func (s *Server) toolUpdateSplit(ctx context.Context, _ *mcp.CallToolRequest, in updateSplitInput) (*mcp.CallToolResult, splitResult, error) {
	d, data, err := in.toData()
	if err != nil {
		return nil, splitResult{}, err
	}
	id := parseSplitID(in.SplitID)
	if err := s.splits.UpdateWithToken(ctx, id, in.EditToken, data); err != nil {
		return nil, splitResult{}, s.toolError("update_split", err)
	}
	res := s.result(id, d)
	res.Message = "Updated the split. Share link: " + res.ShareURL + " (QR code: " + res.QRURL + ")"
	return nil, res, nil
}

func (s *Server) toolGetSplit(ctx context.Context, _ *mcp.CallToolRequest, in getSplitInput) (*mcp.CallToolResult, splitResult, error) {
	split, err := s.splits.Get(ctx, parseSplitID(in.SplitID))
	if err != nil {
		return nil, splitResult{}, s.toolError("get_split", err)
	}
	d, err := splits.ParseData(split.Data)
	if err != nil {
		return nil, splitResult{}, errors.New("this split's data couldn't be read")
	}
	res := s.result(split.ID, d)
	res.Message = "Share link: " + res.ShareURL + " (QR code: " + res.QRURL + ")"
	return nil, res, nil
}

// toolAssignItems applies all of the card's changes or, if any item isn't as
// the card showed it, none of them. The card batches the taps it saves.
func (s *Server) toolAssignItems(ctx context.Context, _ *mcp.CallToolRequest, in assignItemsInput) (*mcp.CallToolResult, splitResult, error) {
	return s.assign(ctx, "assign_items", in.SplitID, in.EditToken, in.Changes)
}

func (s *Server) toolAssignItem(ctx context.Context, _ *mcp.CallToolRequest, in assignItemInput) (*mcp.CallToolResult, splitResult, error) {
	return s.assign(ctx, "assign_item", in.SplitID, in.EditToken, []assignment{in.assignment})
}

func (s *Server) assign(ctx context.Context, tool, splitID, editToken string, changes []assignment) (*mcp.CallToolResult, splitResult, error) {
	if len(changes) == 0 {
		return nil, splitResult{}, errors.New("no changes")
	}
	id := parseSplitID(splitID)
	split, err := s.splits.Get(ctx, id)
	if err != nil {
		return nil, splitResult{}, s.toolError(tool, err)
	}
	d, err := splits.ParseData(split.Data)
	if err != nil {
		return nil, splitResult{}, errors.New("this split's data couldn't be read")
	}
	var names []string
	seen := map[int]bool{}
	for _, c := range changes {
		if seen[c.ItemIndex] {
			return nil, splitResult{}, fmt.Errorf("item %d is changed twice", c.ItemIndex)
		}
		seen[c.ItemIndex] = true
		// The card may be showing an old version of the split (the model, or
		// another card, may have changed it since): only change the items if
		// they're still as the card showed them.
		if c.ItemIndex < 0 || c.ItemIndex >= len(d.Items) || d.Items[c.ItemIndex].Name != strings.TrimSpace(c.ItemName) ||
			!slices.Equal(d.Items[c.ItemIndex].Splitters, trimAll(c.Current)) {
			return nil, splitResult{}, errors.New("the split has changed since this card loaded it; reload it")
		}
		d.Items[c.ItemIndex].Splitters = trimAll(c.Splitters)
		names = append(names, d.Items[c.ItemIndex].Name)
	}
	if err := d.Validate(); err != nil {
		return nil, splitResult{}, err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil, splitResult{}, err
	}
	if err := s.splits.UpdateWithToken(ctx, id, editToken, string(b)); err != nil {
		return nil, splitResult{}, s.toolError(tool, err)
	}
	res := s.result(id, d)
	res.Message = "Updated who had " + strings.Join(names, ", ") + "."
	return nil, res, nil
}

// readMCPApp serves the card. It's read on every request so that, in
// development, a rebuilt card shows up without restarting the server.
func (s *Server) readMCPApp(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	html, err := fs.ReadFile(s.static, mcpAppFile)
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
		URI:      req.Params.URI,
		MIMEType: mcpAppMIMEType,
		Text:     string(html),
		Meta:     mcp.Meta{"ui": map[string]any{"prefersBorder": true}},
	}}}, nil
}

// toolError turns a service error into a message the model can act on.
func (s *Server) toolError(tool string, err error) error {
	switch {
	case errors.Is(err, splits.ErrNotFound):
		return errors.New("no split with that id")
	case errors.Is(err, splits.ErrForbidden):
		return errors.New("wrong edit_token for this split (only splits made with create_split can be updated, using the edit_token it returned)")
	default:
		s.log.Error("mcp tool failed", "tool", tool, "err", err)
		return errors.New("internal error; try again")
	}
}

// toData converts the tool input to the stored shape, validated, and its JSON.
func (in splitInput) toData() (splits.Data, string, error) {
	d := splits.Data{
		Description: strings.TrimSpace(in.Description),
		Venmo:       strings.TrimPrefix(strings.TrimSpace(in.Venmo), "@"),
		Splitters:   trimAll(in.Splitters),
		Items:       []splits.Item{},
	}
	for _, it := range in.Items {
		d.Items = append(d.Items, splits.Item{Name: strings.TrimSpace(it.Name), Price: splits.NumberOf(it.Price), Splitters: trimAll(it.Splitters)})
	}
	if in.Total != nil {
		d.Total = splits.NumberOf(*in.Total)
	}
	if err := d.Validate(); err != nil {
		return d, "", err
	}
	b, err := json.Marshal(d)
	return d, string(b), err
}

func (s *Server) result(id string, d splits.Data) splitResult {
	res := splitResult{
		SplitID:     id,
		ShareURL:    s.opts.PublicURL + "/splits/" + id + "/view",
		QRURL:       s.opts.PublicURL + "/splits/" + id + "/qr",
		Description: d.Description,
		Venmo:       d.Venmo,
		Splitters:   nonNil(d.Splitters),
		Items:       []itemOutput{},
		Summary:     d.Summarize(),
	}
	if d.Total != nil {
		t := float64(*d.Total)
		res.Total = &t
	}
	for _, it := range d.Items {
		res.Items = append(res.Items, itemOutput{Name: it.Name, Price: it.PriceValue(), Splitters: nonNil(it.Splitters)})
	}
	return res
}

// parseSplitID accepts a bare id or a link to the split.
func parseSplitID(s string) string {
	s = strings.TrimSpace(s)
	if _, rest, ok := strings.Cut(s, "/splits/"); ok {
		s, _, _ = strings.Cut(rest, "/")
		s, _, _ = strings.Cut(s, "?")
	}
	return s
}

func trimAll(names []string) []string {
	out := []string{}
	for _, n := range names {
		out = append(out, strings.TrimSpace(n))
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
