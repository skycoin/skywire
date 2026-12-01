// Package commands cmd/apps/skychat/commands/ui_peer_card_test.go c4-app-chat
package commands

import (
	"strings"
	"testing"
)

// TestPeerCardWiring pins that a group message's sender line opens the peer
// card, and that the card closes by its X, Escape and a backdrop click.
func TestPeerCardWiring(t *testing.T) {
	page := embeddedPage(t)
	for _, want := range []string{
		`id="peerCardModal"`,
		`class="msg-sender" onclick="app.openPeerCard(this)"`,
		`onclick="app.closeModal('peerCardModal')"`,
		`'appSettingsModal', 'peerCardModal'].forEach`,
		`app.closeModal('peerCardModal');`,
		`id="pcKey" class="pc-value" data-no-i18n`,
		`onclick="app.peerCardCopy('key')"`,
		`/^\[TG\] (.+?)(?: \(reply to |: )/`,
		`this._bridgeSplit(msg.text)`,
		`<span class="msg-tg-badge">Telegram</span>`,
		`rel="noopener noreferrer"`,
		`this._richText(this._shownText(msg.text))`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html lost %q", want)
		}
	}
}
