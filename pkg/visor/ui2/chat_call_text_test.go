package ui2

import (
	"context"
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
