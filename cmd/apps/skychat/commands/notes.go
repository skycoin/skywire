// Package commands cmd/apps/skychat/commands/notes.go c4-app-chat
package commands

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/history"
)

// noteNetwork is the /message network that keeps a message in this visor's own
// history, the page's Saved Messages, and sends nothing.
const noteNetwork = "local"

var (
	errNoteRecipient = errors.New("a saved message goes to this visor's own public key")
	errNoteStore     = errors.New("persistence not enabled")
)

// noteWrite answers a /message request that saves a note of the visor own.
func noteWrite(w http.ResponseWriter, own string, pk cipher.PubKey, text, replyTo string) {
	if pk.Hex() != own {
		http.Error(w, errNoteRecipient.Error(), http.StatusBadRequest)
		return
	}
	note := history.Message{ID: newEventID(), Text: text, ReplyTo: replyTo}
	if err := noteStore(own, note); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": note.ID}) //nolint:errcheck
}

// noteStore files note under the visor's own key and tells the open pages.
func noteStore(own string, note history.Message) error {
	if historyStore == nil {
		return errNoteStore
	}
	note.Peer, note.Outgoing, note.Timestamp = own, true, time.Now().UTC()
	if err := historyStore.Append(note); err != nil {
		return err
	}
	if hub != nil {
		hub.publishEvent(chatEvent{ID: note.ID, Channel: channelDM, Dir: "out", To: note.Peer, Text: note.Text, FileID: note.FileID, FileName: note.FileName})
	}
	return nil
}
