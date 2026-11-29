// Package group pkg/skychat/group/mention.go c3-app-chat
package group

import (
	"slices"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A mention in a message body is the at sign and the whole public key in
// hex. It needs no envelope, so a visor without mentions shows it as text.

// MentionPrefix starts a mention.
const MentionPrefix = "@"

// mentionKeyLen is the length of a public key in hex.
const mentionKeyLen = 2 * len(cipher.PubKey{})

// MentionText is the mention of pk to put in a message body.
func MentionText(pk cipher.PubKey) string { return MentionPrefix + pk.Hex() }

// MentionPart is a piece of a message body: plain text, or a mention of PK
// when PK is not null.
type MentionPart struct {
	Text string
	PK   cipher.PubKey
}

// MentionParts splits a body into plain text and mentions, in order.
func MentionParts(text string) []MentionPart {
	var parts []MentionPart
	rest := text
	for {
		i := mentionIndex(rest)
		if i < 0 {
			break
		}
		var pk cipher.PubKey
		_ = pk.Set(rest[i+1 : i+1+mentionKeyLen]) //nolint:errcheck // mentionIndex checked it
		if i > 0 {
			parts = append(parts, MentionPart{Text: rest[:i]})
		}
		parts = append(parts, MentionPart{Text: rest[i : i+1+mentionKeyLen], PK: pk})
		rest = rest[i+1+mentionKeyLen:]
	}
	if rest != "" {
		parts = append(parts, MentionPart{Text: rest})
	}
	return parts
}

// MentionKeys are the keys a body mentions, each once, in order.
func MentionKeys(text string) []cipher.PubKey {
	var out []cipher.PubKey
	seen := map[cipher.PubKey]bool{}
	for _, p := range MentionParts(text) {
		if !p.PK.Null() && !seen[p.PK] {
			seen[p.PK] = true
			out = append(out, p.PK)
		}
	}
	return out
}

// MentionIncludes reports whether a body mentions pk.
func MentionIncludes(text string, pk cipher.PubKey) bool {
	return slices.Contains(MentionKeys(text), pk)
}

// mentionIndex is where the first mention in s starts, or -1. A mention is
// the prefix and a valid key in hex, not followed by another hex digit.
func mentionIndex(s string) int {
	off := 0
	for {
		i := strings.Index(s[off:], MentionPrefix)
		if i < 0 {
			return -1
		}
		i += off
		end := i + 1 + mentionKeyLen
		if end <= len(s) && mentionHex(s[i+1:end]) && (end == len(s) || !mentionHexByte(s[end])) {
			var pk cipher.PubKey
			if pk.Set(s[i+1:end]) == nil && !pk.Null() {
				return i
			}
		}
		off = i + 1
	}
}

func mentionHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if !mentionHexByte(s[i]) {
			return false
		}
	}
	return true
}

func mentionHexByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}
