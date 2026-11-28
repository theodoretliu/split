package splits

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Data is a split's contents, the JSON the frontend saves (web/src/stores/SplitStore.tsx).
type Data struct {
	Venmo       string   `json:"venmo"`
	Description string   `json:"description"`
	Splitters   []string `json:"splitters"`
	Items       []Item   `json:"items"`
	Total       *Number  `json:"total,omitempty"`
}

type Item struct {
	Name  string  `json:"name"`
	Price *Number `json:"price,omitempty"`
	// The frontend keeps the price as typed and computes with it in
	// preference to price.
	UnparsedPrice *string  `json:"unparsedPrice,omitempty"`
	Splitters     []string `json:"splitters"`
}

// Number reads a JSON number or numeric string (imports pass values through
// as given), so splits made anywhere can be read.
type Number float64

func (n *Number) UnmarshalJSON(b []byte) error {
	var f float64
	if err := json.Unmarshal(b, &f); err == nil {
		*n = Number(f)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s = strings.TrimSpace(s); s != "" {
		var err error
		if f, err = strconv.ParseFloat(s, 64); err != nil {
			return err
		}
	}
	*n = Number(f)
	return nil
}

func NumberOf(f float64) *Number { n := Number(f); return &n }

func ParseData(data string) (Data, error) {
	var d Data
	err := json.Unmarshal([]byte(data), &d)
	return d, err
}

// PriceValue is the item's price as the frontend computes it, or nil if it
// has none.
func (it Item) PriceValue() *float64 {
	if it.UnparsedPrice != nil && strings.TrimSpace(*it.UnparsedPrice) != "" {
		f, err := strconv.ParseFloat(strings.TrimSpace(*it.UnparsedPrice), 64)
		if err != nil {
			return nil
		}
		return &f
	}
	if it.Price == nil {
		return nil
	}
	f := float64(*it.Price)
	return &f
}

const (
	maxSplitters = 50
	maxItems     = 300
	maxTextLen   = 200
)

// Validate checks data written by an API client other than the frontend
// (which saves work in progress, so isn't held to this): names are distinct
// and non-empty, every item's splitters are splitters, and numbers are sane.
func (d Data) Validate() error {
	if len(d.Splitters) > maxSplitters {
		return fmt.Errorf("a split can have at most %d splitters", maxSplitters)
	}
	if len(d.Items) > maxItems {
		return fmt.Errorf("a split can have at most %d items", maxItems)
	}
	if len(d.Description) > maxTextLen || len(d.Venmo) > maxTextLen {
		return errors.New("description or venmo is too long")
	}
	for i, n := range d.Splitters {
		if n == "" {
			return errors.New("splitter names can't be empty")
		}
		if len(n) > maxTextLen {
			return fmt.Errorf("splitter name %.20q... is too long", n)
		}
		if slices.Contains(d.Splitters[:i], n) {
			return fmt.Errorf("%q is listed twice in splitters; give each person a distinct name", n)
		}
	}
	for _, it := range d.Items {
		if len(it.Name) > maxTextLen {
			return fmt.Errorf("item name %.20q... is too long", it.Name)
		}
		if p := it.PriceValue(); p != nil && !sane(*p) {
			return fmt.Errorf("item %q: price must be a reasonable number", it.Name)
		}
		for j, n := range it.Splitters {
			if !slices.Contains(d.Splitters, n) {
				return fmt.Errorf("item %q: %q isn't one of the splitters (%s)", it.Name, n, strings.Join(d.Splitters, ", "))
			}
			if slices.Contains(it.Splitters[:j], n) {
				return fmt.Errorf("item %q: %q is listed twice", it.Name, n)
			}
		}
	}
	if d.Total != nil && (!sane(float64(*d.Total)) || *d.Total < 0) {
		return errors.New("total must be a non-negative, reasonable number")
	}
	return nil
}

func sane(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) && math.Abs(f) <= 1e9 }

type Summary struct {
	Subtotal float64  `json:"subtotal" jsonschema:"sum of the assigned items' prices"`
	Owes     []Owe    `json:"owes,omitempty" jsonschema:"what each person owes, as the share page computes it"`
	Warnings []string `json:"warnings,omitempty" jsonschema:"problems worth fixing or telling the user about"`
}

type Owe struct {
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

// Summarize works out what each person owes the way the share page does
// (web/src/calculate.tsx): each item is split evenly between its splitters,
// then everyone's share is scaled so the shares add up to the total.
func (d Data) Summarize() Summary {
	var sum Summary
	shares := map[string]float64{}
	for _, it := range d.Items {
		p := it.PriceValue()
		switch {
		case p == nil:
			sum.Warnings = append(sum.Warnings, fmt.Sprintf("%q has no price", it.Name))
		case len(it.Splitters) == 0:
			sum.Warnings = append(sum.Warnings, fmt.Sprintf("%q isn't assigned to anyone, so it's left out of the split", it.Name))
		default:
			sum.Subtotal += *p
			for _, n := range it.Splitters {
				shares[n] += *p / float64(len(it.Splitters))
			}
		}
	}
	sum.Subtotal = round2(sum.Subtotal)

	switch {
	case len(d.Splitters) == 0:
		sum.Warnings = append(sum.Warnings, "there are no splitters yet")
	case d.Total == nil:
		sum.Warnings = append(sum.Warnings, "the total isn't set, so everyone owes $0 until it is")
	case sum.Subtotal == 0:
		sum.Warnings = append(sum.Warnings, "no priced items are assigned, so nobody owes anything yet")
	default:
		total := float64(*d.Total)
		for _, n := range d.Splitters {
			sum.Owes = append(sum.Owes, Owe{Name: n, Amount: round2(shares[n] * total / sum.Subtotal)})
			if _, ok := shares[n]; !ok {
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("%s isn't on any item, so owes $0", n))
			}
		}
		if total < sum.Subtotal {
			sum.Warnings = append(sum.Warnings, fmt.Sprintf("the total (%.2f) is less than the assigned items' subtotal (%.2f); check that it includes tax and tip and that no items are missing", total, sum.Subtotal))
		}
	}
	if d.Venmo == "" {
		sum.Warnings = append(sum.Warnings, "no Venmo username is set, so the page's Pay with Venmo button won't know who to pay")
	}
	return sum
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
