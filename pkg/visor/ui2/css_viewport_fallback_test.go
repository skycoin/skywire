package ui2

import (
	"os"
	"strings"
	"testing"
)

// TestCSSDynamicViewportFallback requires a vh declaration before every dvh
// one. An engine without dvh drops the declaration, and the chat then has no
// height and cannot scroll on that phone (Skywire group, 2026-12-09).
func TestCSSDynamicViewportFallback(t *testing.T) {
	css, err := os.ReadFile("static/ui2.css")
	if err != nil {
		t.Fatal(err)
	}
	decls := strings.FieldsFunc(string(css), func(r rune) bool { return r == ';' || r == '{' || r == '}' })
	for i, d := range decls {
		d = strings.TrimSpace(d)
		if !strings.Contains(d, "dvh") {
			continue
		}
		want := strings.ReplaceAll(d, "dvh", "vh")
		if i == 0 || strings.TrimSpace(decls[i-1]) != want {
			t.Errorf("ui2.css: %q needs the fallback %q right before it", d, want)
		}
	}
}
