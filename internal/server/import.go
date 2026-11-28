package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// decodeImport converts the compact ?q= import format into split data.
//
// q is base64 of JSON like
//
//	{"total": 42.5, "venmo": "...", "description": "...",
//	 "splitters": ["alice", "bob"],
//	 "data": [["Pizza", 20, 1, 1], ["Beer", 8, 0, 1]]}
//
// where each row of "data" is name, price, then a 1 for each splitter (by
// index) sharing that item. The result is the same shape the frontend saves.
func decodeImport(q string) (string, error) {
	raw, err := decodeBase64Leniently(q)
	if err != nil {
		return "", errors.New("q is not valid base64")
	}

	var in struct {
		Total       json.RawMessage   `json:"total"`
		Venmo       json.RawMessage   `json:"venmo"`
		Description json.RawMessage   `json:"description"`
		Splitters   []json.RawMessage `json:"splitters"`
		Data        [][]json.RawMessage
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", errors.New("q is not a valid split import")
	}

	type item struct {
		Name      json.RawMessage   `json:"name"`
		Price     json.RawMessage   `json:"price"`
		Splitters []json.RawMessage `json:"splitters"`
	}
	out := struct {
		Total       json.RawMessage   `json:"total"`
		Venmo       json.RawMessage   `json:"venmo"`
		Description json.RawMessage   `json:"description"`
		Splitters   []json.RawMessage `json:"splitters"`
		Items       []item            `json:"items"`
	}{in.Total, in.Venmo, in.Description, in.Splitters, []item{}}
	if out.Splitters == nil {
		out.Splitters = []json.RawMessage{}
	}

	for _, row := range in.Data {
		it := item{Splitters: []json.RawMessage{}}
		if len(row) > 0 {
			it.Name = row[0]
		}
		if len(row) > 1 {
			it.Price = row[1]
		}
		for i := 2; i < len(row); i++ {
			var check float64
			if json.Unmarshal(row[i], &check) == nil && check == 1 && i-2 < len(in.Splitters) {
				it.Splitters = append(it.Splitters, in.Splitters[i-2])
			}
		}
		out.Items = append(out.Items, it)
	}

	b, err := json.Marshal(out)
	return string(b), err
}

// decodeBase64Leniently decodes like Ruby's Base64.decode64, which the Rails
// app used: it stops at the first '=' and skips characters outside the base64
// alphabet. It also accepts URL-safe base64, and reads spaces as '+' (an
// unescaped '+' in a query string arrives as a space).
func decodeBase64Leniently(s string) ([]byte, error) {
	if i := strings.IndexByte(s, '='); i >= 0 {
		s = s[:i]
	}
	clean := make([]byte, 0, len(s))
	for _, c := range []byte(s) {
		switch {
		case c == ' ' || c == '-':
			clean = append(clean, '+')
		case c == '_':
			clean = append(clean, '/')
		case c == '+' || c == '/' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z':
			clean = append(clean, c)
		}
	}
	return base64.RawStdEncoding.DecodeString(string(clean))
}
