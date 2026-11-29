// Package group pkg/skychat/group/mention_test.go c3-app-chat
package group

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestMentionParts(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	text := "hi " + MentionText(a) + ", and " + MentionText(b) + " and " + MentionText(a) + "!"
	parts := MentionParts(text)
	require.Len(t, parts, 7)
	require.Equal(t, "hi ", parts[0].Text)
	require.Equal(t, a, parts[1].PK)
	require.Equal(t, MentionText(a), parts[1].Text)
	require.True(t, parts[2].PK.Null())
	require.Equal(t, b, parts[3].PK)
	require.Equal(t, "!", parts[6].Text)

	var joined strings.Builder
	for _, p := range parts {
		joined.WriteString(p.Text)
	}
	require.Equal(t, text, joined.String())
	require.Equal(t, []cipher.PubKey{a, b}, MentionKeys(text))
	require.True(t, MentionIncludes(text, b))

	c, _ := cipher.GenerateKeyPair()
	require.False(t, MentionIncludes(text, c))
}

func TestMentionPartsRejects(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	for _, s := range []string{
		"",
		"@",
		"mail me @ home",
		"@" + a.Hex()[:65],
		"@" + a.Hex() + "0",
		"@" + strings.Repeat("0", 66),
		"@" + strings.Repeat("g", 66),
	} {
		require.Empty(t, MentionKeys(s), s)
		if s != "" {
			require.Equal(t, []MentionPart{{Text: s}}, MentionParts(s), s)
		}
	}
	upper := "@" + strings.ToUpper(a.Hex())
	require.Equal(t, []cipher.PubKey{a}, MentionKeys(upper))
	require.Equal(t, []cipher.PubKey{a}, MentionKeys("@@"+a.Hex()))
}
