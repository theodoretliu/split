package server

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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

// The tools' results also render in the chat as a card with the split's QR
// code, on hosts that support MCP Apps
// (https://modelcontextprotocol.io/extensions/apps): each tool names the
// card's ui:// resource, and the host shows mcp_app.html in an iframe and
// sends it the tool result. The QR code goes in the result's _meta, which
// hosts pass to the card and aren't meant to show the model.
const (
	mcpAppURI      = "ui://split/split-card.html"
	mcpAppMIMEType = "text/html;profile=mcp-app"
	qrSVGMetaKey   = "split/qr_svg"
)

//go:embed mcp_app.html
var mcpAppHTML string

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

To change a split, call update_split with its split_id and edit_token (both returned by create_split) and the complete new contents: it replaces everything, so resend every field, not just what changed. The split's page is read-only for everyone, so corrections can only be made with update_split.`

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

	no, yes := false, true
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "create_split",
		Title: "Create split",
		Description: "Create a split from a receipt: the people, the items (pre-tax prices, each with who shared it) and the " +
			"final total including tax and tip. Returns split_id and edit_token (needed for update_split) and the share_url " +
			"and qr_url to give the user.",
		Annotations: &mcp.ToolAnnotations{Title: "Create split", DestructiveHint: &no, OpenWorldHint: &yes},
		Meta:        mcpAppToolMeta,
	}, s.toolCreateSplit)

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "update_split",
		Title: "Update split",
		Description: "Replace a split's contents. Takes the same fields as create_split plus its split_id and edit_token. " +
			"Anything left out is removed, so send the complete split, not just the changes.",
		Annotations: &mcp.ToolAnnotations{Title: "Update split", DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &yes},
		Meta:        mcpAppToolMeta,
	}, s.toolUpdateSplit)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_split",
		Title:       "Get split",
		Description: "Look up a split's current contents and what each person owes.",
		Annotations: &mcp.ToolAnnotations{Title: "Get split", ReadOnlyHint: true, OpenWorldHint: &no},
		Meta:        mcpAppToolMeta,
	}, s.toolGetSplit)

	// If the host doesn't pass the result's _meta to the card, the card loads
	// the QR code from the site instead, so the CSP allows images from it.
	appMeta := mcp.Meta{"ui": map[string]any{
		"csp":           map[string]any{"resourceDomains": []string{s.opts.PublicURL}},
		"prefersBorder": true,
	}}
	srv.AddResource(&mcp.Resource{
		URI:         mcpAppURI,
		Name:        "split-card",
		Title:       "Split",
		Description: "Shows a split's QR code and what each person owes",
		MIMEType:    mcpAppMIMEType,
		Meta:        appMeta,
	}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI:      mcpAppURI,
			MIMEType: mcpAppMIMEType,
			Text:     mcpAppHTML,
			Meta:     appMeta,
		}}}, nil
	})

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
	return resultMeta(res), res, nil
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
	return resultMeta(res), res, nil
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
	return resultMeta(res), res, nil
}

// resultMeta returns a tool result carrying the share link's QR code, for the
// card. The SDK fills in the content and structuredContent from res.
func resultMeta(res splitResult) *mcp.CallToolResult {
	svg, err := qrSVG(res.ShareURL)
	if err != nil {
		return nil // the card falls back to fetching qr_url + ".svg"
	}
	return &mcp.CallToolResult{Meta: mcp.Meta{qrSVGMetaKey: svg}}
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
