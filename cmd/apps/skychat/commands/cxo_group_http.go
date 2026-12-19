// Package commands cmd/apps/skychat/commands/cxo_group_http.go c4-app-chat
// serves the /group list, send and history routes for a standalone
// --cxo-group, so the web page shows it as one group.
package commands

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/group"
)

// cxoGroupHistoryCap bounds how many messages a history request replays from
// the group's feeds.
const cxoGroupHistoryCap = 5000

// registerCXOGroupHTTPHandlers serves the part of the /group API the web page
// needs to show a --cxo-group as one group thread when there is no visor: the
// list, send and history. Without it the page sees no group and files every
// message as a DM from its sender.
func registerCXOGroupHTTPHandlers(mux *http.ServeMux) {
	if cxoGroup == "" {
		return
	}
	mux.HandleFunc("/group", requireAuthFunc(cxoGroupListHandler))
	mux.HandleFunc("/group/", requireAuthFunc(cxoGroupItemHandler))
}

// cxoIdentityPK is the CXO identity, or the null key before CXO starts.
func cxoIdentityPK() cipher.PubKey {
	cxoMu.Lock()
	defer cxoMu.Unlock()
	return cxoMyPK
}

// cxoGroupSession returns the open group session, or nil while it starts.
func cxoGroupSession() *group.Session {
	cxoMu.Lock()
	defer cxoMu.Unlock()
	return cxoGroupSess
}

func cxoGroupListHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if cxoGroupSession() == nil {
		// The page retries a 503 while the group comes up.
		http.Error(w, "cxo group starting", http.StatusServiceUnavailable)
		return
	}
	cxoMu.Lock()
	owner := cxoGroupOwnerPK
	members := append([]cipher.PubKey(nil), cxoGroupMembers...)
	role := cxoGroupRole
	cxoMu.Unlock()
	name := cxoGroupName
	if name == "" {
		name = cxoGroup
	}
	writeJSON(w, []map[string]any{{
		"id":       cxoGroup,
		"name":     name,
		"owner_pk": owner,
		"mode":     group.ModePublic,
		"kind":     group.KindPrivate,
		"members":  members,
		"role":     role,
		"status":   group.StatusActive,
	}})
}

func cxoGroupItemHandler(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/group/")
	id, action, _ := strings.Cut(rest, "/")
	if id != cxoGroup {
		http.Error(w, "unknown group", http.StatusNotFound)
		return
	}
	sess := cxoGroupSession()
	if sess == nil {
		http.Error(w, "cxo group starting", http.StatusServiceUnavailable)
		return
	}
	switch {
	case action == "send" && r.Method == http.MethodPost:
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(body.Text) == "" {
			http.Error(w, "text required", http.StatusBadRequest)
			return
		}
		if err := sess.Send(body.Text); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case action == "history" && r.Method == http.MethodGet:
		writeJSON(w, cxoGroupHistoryRows(sess, r))
	default:
		http.Error(w, "not available for a --cxo-group without a visor", http.StatusNotImplemented)
	}
}

// cxoGroupHistoryRows is one page of history, oldest first, in the row shape
// the page reads from the visor's /group/<id>/history.
func cxoGroupHistoryRows(sess *group.Session, r *http.Request) []map[string]any {
	limit := 100
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 1000 {
		limit = n
	}
	var before int64
	if ns, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64); err == nil && ns > 0 {
		before = ns
	}
	var msgs []group.Message
	sess.ReplayHistoryThrough(func(_ string, _ cipher.PubKey, m group.Message) {
		if before == 0 || m.TS.UnixNano() < before {
			msgs = append(msgs, m)
		}
	}, cxoGroupHistoryCap)
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].TS.Before(msgs[j].TS) })
	if len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	rows := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		rows = append(rows, map[string]any{
			"sender_pk": m.SenderPK.Hex(),
			"text":      m.Text,
			"ts":        m.TS.Format(time.RFC3339Nano),
			"ts_nano":   m.TS.UnixNano(),
		})
	}
	return rows
}

// surfaceCXOGroupMessage sends a group message to the page as a group event
// (channel, group_id, ts_nano), the same shape the visor's group poll sends,
// and records it for /events.
func surfaceCXOGroupMessage(sender cipher.PubKey, msg group.Message, dir string) {
	if chatCtrl != nil && dir == "in" {
		chatCtrl.NoteInbound()
	}
	envelope := map[string]any{
		"sender":   sender.Hex(),
		"message":  msg.Text,
		"channel":  channelGroup,
		"group_id": cxoGroup,
		"ts":       msg.TS.Format(time.RFC3339Nano),
		"ts_nano":  msg.TS.UnixNano(),
	}
	if rmeta, ok := parseReplyText(msg.Text); ok {
		envelope["message"] = rmeta.Text
		enrichReplyRow(envelope, rmeta)
	} else if fmeta, ok := parseForwardText(msg.Text); ok {
		envelope["message"] = fmeta.Text
		enrichForwardRow(envelope, fmeta)
	}
	if body, err := json.Marshal(envelope); err == nil {
		hub.broadcast(string(body))
	}
	hub.recordEvent(chatEvent{
		ID:        newEventID(),
		Channel:   channelGroup,
		Transport: "cxo",
		Dir:       dir,
		From:      sender.Hex(),
		GroupID:   cxoGroup,
		Text:      msg.Text,
		Len:       len(msg.Text),
	})
}
