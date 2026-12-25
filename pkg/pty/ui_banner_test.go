//go:build !mobile

package pty

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestBannerFitsScreen checks that a narrow terminal gets the stacked title
// and any other the wide one.
func TestBannerFitsScreen(t *testing.T) {
	ui := NewUI(NetUIDialer("unix", "/x"), DefaultUIConfig())
	for _, tc := range []struct{ cols, width int }{{0, 68}, {40, 26}, {67, 26}, {68, 68}, {120, 68}} {
		var b bytes.Buffer
		if err := ui.writeBanner(&b, "addr", 1, tc.cols); err != nil {
			t.Fatal(err)
		}
		title, _, _ := strings.Cut(b.String(), "PTY-HOST")
		width := 0
		for _, line := range strings.Split(title, "\n") {
			width = max(width, utf8.RuneCountInString(strings.TrimSpace(line)))
		}
		if width != tc.width {
			t.Errorf("%d columns: title is %d wide, want %d", tc.cols, width, tc.width)
		}
	}
}
