package visor

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLinkPreviewOrigin(t *testing.T) {
	page := withLinkPreview([]byte(deskShellTemplate))
	r := httptest.NewRequest("GET", "http://skywire.dev/", nil)
	r.Header.Set("X-Forwarded-Proto", "https")
	out := string(linkPreviewOrigin(page, r))
	for _, want := range []string{
		`og:image" content="https://skywire.dev/og-skywire-card.jpg"`,
		`twitter:card" content="summary_large_image"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(out, linkPreviewOriginPlaceholder) {
		t.Fatal("token left in page")
	}
}
