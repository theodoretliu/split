package server

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"rsc.io/qr"

	"github.com/theodoretliu/split/internal/splits"
)

// qrPage (GET /splits/{id}/qr) shows a large QR code of the split's share
// link, to hold up to the table. GET /splits/{id}/qr.svg is just the image.
func (s *Server) qrPage(w http.ResponseWriter, r *http.Request) {
	s.serveQR(w, r, false)
}

func (s *Server) qrSVG(w http.ResponseWriter, r *http.Request) {
	s.serveQR(w, r, true)
}

func (s *Server) serveQR(w http.ResponseWriter, r *http.Request, svgOnly bool) {
	id := chi.URLParam(r, "id")
	split, err := s.splits.Get(r.Context(), id)
	if errors.Is(err, splits.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	shareURL := s.opts.PublicURL + "/splits/" + split.ID + "/view"
	svg, err := qrSVG(shareURL)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	if svgOnly {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write([]byte(svg))
		return
	}
	var description string
	if d, err := splits.ParseData(split.Data); err == nil {
		description = d.Description
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	qrPageTemplate.Execute(w, map[string]any{
		"Description": description,
		"ShareURL":    shareURL,
		"SVG":         template.HTML(svg),
	})
}

// qrSVG renders text as a QR code in SVG, one unit per module, with the
// standard four-module quiet zone.
func qrSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 4
	size := code.Size + 2*quiet
	var path strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; {
			if !code.Black(x, y) {
				x++
				continue
			}
			// One rectangle per run of black modules in the row.
			start := x
			for x < code.Size && code.Black(x, y) {
				x++
			}
			fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", start+quiet, y+quiet, x-start, x-start)
		}
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<rect width="100%%" height="100%%" fill="#fff"/><path fill="#000" d="%s"/></svg>`, size, size, path.String()), nil
}

var qrPageTemplate = template.Must(template.New("qr").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>{{if .Description}}{{.Description}} · {{end}}Split</title>
<style>
  body { margin: 0; min-height: 100vh; display: flex; flex-direction: column; align-items: center; justify-content: center;
         gap: 1.25rem; padding: 1.5rem; box-sizing: border-box; background: #fff; color: #111;
         font-family: system-ui, -apple-system, sans-serif; text-align: center; }
  h1 { margin: 0; font-size: 1.5rem; font-weight: 600; }
  p { margin: 0; color: #555; }
  .qr { width: min(80vw, 70vh, 480px); }
  .qr svg { display: block; width: 100%; height: auto; }
  a { color: #111; word-break: break-all; font-size: 0.9rem; }
</style>
</head>
<body>
  {{if .Description}}<h1>{{.Description}}</h1>{{end}}
  <p>Scan to see what you owe</p>
  <div class="qr">{{.SVG}}</div>
  <a href="{{.ShareURL}}">{{.ShareURL}}</a>
</body>
</html>
`))
