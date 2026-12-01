// Package ui2 pkg/visor/ui2/chat_text.go c3-vis-core
package ui2

import (
	"net/url"
	"regexp"
	"strings"
)

// chatLinkRE finds [text](url) and bare URLs. Only http and https match, so
// a javascript: or data: target stays plain text.
var chatLinkRE = regexp.MustCompile(`\[([^\[\]\n]{1,300})\]\(((?i:https?)://[^\s()<>]+(?:\([^\s()<>]*\)[^\s()<>]*)*)\)|(?i:https?)://[^\s<>"'\x60]+`)

// chatLinkParts splits plain text into text and links. A [text](url) link
// keeps its URL in the part, so the page can show the real target.
func chatLinkParts(text string) []ChatTextPart {
	var out []ChatTextPart
	at := 0
	for _, m := range chatLinkRE.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[0], m[1]
		label, target := "", ""
		if m[2] >= 0 {
			label, target = text[m[2]:m[3]], text[m[4]:m[5]]
		} else {
			target = chatLinkTrim(text[start:end])
			end = start + len(target)
			label = target
		}
		if !chatLinkAllowed(target) {
			continue
		}
		if start > at {
			out = append(out, ChatTextPart{Text: text[at:start]})
		}
		out = append(out, ChatTextPart{Text: label, URL: target})
		at = end
	}
	if at < len(text) {
		out = append(out, ChatTextPart{Text: text[at:]})
	}
	return out
}

// chatLinkTrim drops the punctuation that ends a sentence after a bare URL,
// and a closing parenthesis that has no opening one inside the URL.
func chatLinkTrim(s string) string {
	for s != "" {
		last := s[len(s)-1]
		switch {
		case strings.IndexByte(".,;:!?", last) >= 0:
			s = s[:len(s)-1]
		case last == ')' && strings.Count(s, ")") > strings.Count(s, "("):
			s = s[:len(s)-1]
		default:
			return s
		}
	}
	return s
}

func chatLinkAllowed(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}

// chatBridgeRE matches a line the Telegram bridge relayed, as
// "[TG] Name: text" or "[TG] Name (reply to Who: quote): text".
var chatBridgeRE = regexp.MustCompile(`(?s)^\[TG\] (.+?)(?: \(reply to (.*?)\)|): (.*)$`)

// chatBridgeSplit splits a relayed line into the Telegram sender, the reply
// note the bridge wrote for a reply, and the text.
func chatBridgeSplit(text string) (name, reply, body string, ok bool) {
	m := chatBridgeRE.FindStringSubmatch(text)
	if m == nil {
		return "", "", "", false
	}
	return chatClip(m[1], 64), m[2], m[3], true
}
