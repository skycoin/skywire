// Package climail cmd/skywire-cli/commands/mail/mailbox_test.go c4-vis-cli
package climail

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skymail"
)

func TestRenderMessageEscapeCodes(t *testing.T) {
	m := &skymail.Rendered{}
	m.From, m.Subject = "\x1b[2Jbob", "a\nVerified: yes"
	m.Text = "one\r\ntwo\x1b]0;title\a"
	out := renderMessage(m)
	require.NotContains(t, out, "\x1b")
	require.Contains(t, out, "Subject: a Verified: yes\n")
	require.Contains(t, out, "one\ntwo\uFFFD]0;title\uFFFD\n")
}

func TestRefused(t *testing.T) {
	res := &skymail.SendResult{Recipients: []skymail.RcptResult{{}, {Err: "offline", Queued: true}, {Err: "whitelist"}}}
	require.Equal(t, 1, refused(res))
}

func TestWhitelistRemoveAbsentKey(t *testing.T) {
	one, _ := cipher.GenerateKeyPair()
	two, _ := cipher.GenerateKeyPair()
	_, err := editWhitelist([]cipher.PubKey{one}, "rm", []string{two.Hex()})
	require.Error(t, err)
	left, err := editWhitelist([]cipher.PubKey{one, two}, "rm", []string{two.Hex()})
	require.NoError(t, err)
	require.Equal(t, []cipher.PubKey{one}, left)
}
