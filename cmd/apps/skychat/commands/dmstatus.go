// Package commands cmd/apps/skychat/commands/dmstatus.go c4-app-chat
//
// DM status. The browser owns pending, sent and failed, while received and read come from peer
// receipts as "dm-status" /sse events keyed by the sender's message id.
package commands

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// DM status values (also the strings the browser renders as ticks).
const (
	dmStatusReceived = "received"
	dmStatusRead     = "read"
	// dmStatusDeleted marks a message deleted for everyone. It is broadcast to the deleter's UI
	// and, through OnDelete, to the recipient's.
	dmStatusDeleted = "deleted"
)

// staleAckWindow is how long a send waits for chat-ack before its conn is evicted as half-open.
// It is generous so a momentarily slow peer does not lose a healthy conn.
const staleAckWindow = 20 * time.Second

// broadcastDMStatus emits a dm-status event on /sse for the sender-side message id and the
// peer's PK hex. An empty id is a no-op.
func broadcastDMStatus(id, status, peer string) {
	if id == "" {
		return
	}
	body, err := json.Marshal(map[string]string{
		"channel": "dm-status",
		"id":      id,
		"status":  status,
		"peer":    peer,
	})
	if err != nil {
		appLog("dm-status marshal failed: %v", err)
		return
	}
	hub.broadcast(string(body))
}

// sendReadReceipt sends a chat-read envelope for message id to peer. It is best-effort, and a
// failure only means the tick never advances.
func sendReadReceipt(ctx context.Context, peer cipher.PubKey, id string) error {
	env := message.Envelope{Type: message.TypeRead, ID: id}
	payload, err := env.Marshal()
	if err != nil {
		return err
	}
	if chatCtrl == nil {
		return errors.New("skychat: dm controller not started")
	}
	// SendRaw reuses the controller's cached conn (or dials one) and writes the
	// frame as-is — no envelope wrapping, no persistence, nothing surfaced.
	return chatCtrl.SendRaw(ctx, peer, payload)
}

// forgetPersisted erases the stored copy of message id, for both deleter and recipient. It also
// removes it from the /sse replay ring, which would show it again on the next page load.
func forgetPersisted(peer, id string) {
	if id == "" {
		return
	}
	if hub != nil {
		hub.forgetMessage(peer, id)
	}
	if historyStore == nil {
		return
	}
	switch found, err := historyStore.DeleteByID(peer, id); {
	case err != nil:
		appLog("skychat: history delete %s for %s failed: %v", id, peer, err)
	case !found:
		// Nothing stored under that id — persistence off when it arrived, or
		// the record already aged out. The live tombstone still applies.
		chatLog.Debugf("history: no stored copy of %s for %s", id, peer)
	}
}

// deleteHandler serves POST /delete {pk, id}. It sends the peer a chat-delete, drops our copy
// and broadcasts "deleted" so our own bubble tombstones at once.
func deleteHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			PK string `json:"pk"`
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		peer, err := parsePK(body.PK)
		if err != nil {
			http.Error(w, "invalid pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(body.ID) == "" {
			http.Error(w, "missing id", http.StatusBadRequest)
			return
		}
		if pairMessageSent(peer, body.ID) {
			if err := pairMessageDelete(peer, body.ID); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if chatCtrl == nil {
			http.Error(w, "chat controller not ready", http.StatusServiceUnavailable)
			return
		}
		// Kept until the peer acknowledges it, and sent again until then: the
		// peer may be offline, or the cached conn dead without our knowing.
		deletes.add(peer.Hex(), body.ID)
		forgetPersisted(peer.Hex(), body.ID)
		broadcastDMStatus(body.ID, dmStatusDeleted, peer.Hex())
		// In the background, so an unreachable peer does not hold the request.
		ctrl := chatCtrl
		go func() {
			sctx, cancel := context.WithTimeout(ctx, deleteSendBudget)
			defer cancel()
			if err := ctrl.SendDelete(sctx, peer, body.ID); err != nil {
				appLog("skychat: delete %s to %s failed, will retry: %v", body.ID, peer, err)
			}
		}()
		w.WriteHeader(http.StatusNoContent)
	}
}

// forgetHandler serves POST /history/forget {pk, id or all} and erases only our stored copy,
// which would otherwise reload. It sends no chat-delete and broadcasts no dm-status.
func forgetHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if historyStore == nil {
		// Persistence is off, so there is no stored copy to forget and the
		// caller's local removal is already the whole story.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var body struct {
		PK  string `json:"pk"`
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	peer, err := parsePK(body.PK)
	if err != nil {
		http.Error(w, "invalid pk: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.All {
		// Call records share the bucket (voice_calllog builds /calls from history), so they go too.
		n, err := historyStore.DeletePeer(peer.Hex())
		if err != nil {
			appLog("skychat: history delete of the conversation with %s failed: %v", peer.Hex(), err)
			http.Error(w, "history delete failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		// And from the /sse replay ring, or the page's next load is handed
		// the last few messages back as live events — see sseHub.forgetPeer.
		if hub != nil {
			hub.forgetPeer(peer.Hex())
		}
		chatLog.Debugf("history: forgot the conversation with %s (%d messages)", peer.Hex(), n)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.TrimSpace(body.ID) == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	forgetPersisted(peer.Hex(), body.ID)
	w.WriteHeader(http.StatusNoContent)
}

// readReceiptHandler serves POST /read-receipt {pk, ids} and tells pk which of its
// messages were displayed here.
func readReceiptHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			PK  string   `json:"pk"`
			ID  string   `json:"id,omitempty"`
			IDs []string `json:"ids,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		peer, err := parsePK(body.PK)
		if err != nil {
			http.Error(w, "invalid pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		if appCl == nil {
			http.Error(w, "standalone mode: no visor transport for read receipts", http.StatusServiceUnavailable)
			return
		}
		ids := body.IDs
		if strings.TrimSpace(body.ID) != "" {
			ids = append(ids, body.ID)
		}
		for _, id := range ids {
			if strings.TrimSpace(id) == "" {
				continue
			}
			if err := sendReadReceipt(ctx, peer, id); err != nil {
				appLog("skychat: read-receipt %s to %s failed: %v", id, peer, err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
