package server

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"rsc.io/qr"
)

// The SVG draws exactly the code's black modules, offset by the quiet zone.
func TestQRSVGMatchesCode(t *testing.T) {
	const text = "https://split.example/splits/0b6e3a5c-1d9f-4f6e-9a39-6f1f6d2c8e11/view"
	svg, err := qrSVG(text)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := qr.Encode(text, qr.M)
	if !strings.Contains(svg, fmt.Sprintf(`viewBox="0 0 %d %d"`, code.Size+8, code.Size+8)) {
		t.Fatalf("viewBox: %.120s", svg)
	}
	drawn := map[[2]int]bool{}
	for _, m := range regexp.MustCompile(`M(\d+) (\d+)h(\d+)v1h-(\d+)z`).FindAllStringSubmatch(svg, -1) {
		var x, y, w, back int
		fmt.Sscan(m[1]+" "+m[2]+" "+m[3]+" "+m[4], &x, &y, &w, &back)
		if w != back || w < 1 {
			t.Fatalf("bad run %s", m[0])
		}
		for i := 0; i < w; i++ {
			drawn[[2]int{x + i - 4, y - 4}] = true
		}
	}
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if drawn[[2]int{x, y}] != code.Black(x, y) {
				t.Fatalf("module (%d,%d): drawn %v, code %v", x, y, drawn[[2]int{x, y}], code.Black(x, y))
			}
			delete(drawn, [2]int{x, y})
		}
	}
	if len(drawn) != 0 {
		t.Errorf("%d modules drawn outside the code", len(drawn))
	}
}
