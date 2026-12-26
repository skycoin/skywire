package ui2

import (
	"os"
	"strings"
	"testing"
)

// TestCSSDynamicViewportFallback requires a vh declaration before every dvh one. Engines
// without dvh drop it, leaving the chat with no height and unable to scroll.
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
