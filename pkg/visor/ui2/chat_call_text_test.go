package ui2

import (
	"context"
	"strings"
	"testing"
)

func TestChatCallTextTranslatesOutcome(t *testing.T) {
	zh := With(context.Background(), Page{Base: "./", Lang: "zh"}, NewCatalog(Translations()))
	cases := map[string]string{
		"\U0001F4DE Unanswered call":      "\U0001F4DE 未接通的去电",
		"\U0001F4DE Missed call":          "\U0001F4DE 未接来电",
		"\U0001F4DE Outgoing call · 1:05": "\U0001F4DE 去电 · 1:05",
		"\U0001F4DE something else":       "\U0001F4DE something else",
		"Unanswered call":                 "Unanswered call",
		"hello":                           "hello",
	}
	for in, want := range cases {
		if got := chatCallText(zh, in); got != want {
			t.Errorf("chatCallText(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestChatCallNewMessageKey checks the Call button of a new message sends the
// key field, which is in the header and not inside the message form.
func TestChatCallNewMessageKey(t *testing.T) {
	ctx := With(context.Background(), Page{Base: "./", Lang: "en"}, NewCatalog(Translations()))
	var page strings.Builder
	if err := chatDirectMain(Chat{Voice: Voice{CanCall: true}}).Render(ctx, &page); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`hx-include="#chat-to"`, `<input id="chat-to"`} {
		if !strings.Contains(page.String(), want) {
			t.Errorf("the page has no %s", want)
		}
	}
}
