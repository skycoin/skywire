// Package commands cmd/apps/skychat/commands/notes_test.go c4-app-chat
package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/history"
)

func TestNoteWrite(t *testing.T) {
	withChatLog(t)
	restoreHistoryStore(t)
	historyStore = newTempStore(t, history.Limits{})
	own, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()

	post := func(pk cipher.PubKey) int {
		w := httptest.NewRecorder()
		noteWrite(w, own.Hex(), pk, "buy milk", "")
		return w.Code
	}
	require.Equal(t, http.StatusOK, post(own))
	require.Equal(t, http.StatusBadRequest, post(other))
	msgs, err := historyStore.ListByPeer(own.Hex(), 0)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.True(t, msgs[0].Outgoing)
	require.Equal(t, "buy milk", msgs[0].Text)
	require.NotEmpty(t, msgs[0].ID)
}

func TestHistoryEveryPeer(t *testing.T) {
	withChatLog(t)
	restoreHistoryStore(t)
	historyStore = newTempStore(t, history.Limits{})
	quiet, _ := cipher.GenerateKeyPair()
	busy, _ := cipher.GenerateKeyPair()
	at := time.Now().Add(-time.Hour).UTC()
	require.NoError(t, historyStore.Append(history.Message{Peer: quiet.Hex(), Text: "old", Timestamp: at}))
	require.NoError(t, historyStore.Append(history.Message{Peer: quiet.Hex(), Text: "last", Timestamp: at.Add(time.Second)}))
	for i := range 3 {
		require.NoError(t, historyStore.Append(history.Message{Peer: busy.Hex(), Text: "x", Timestamp: at.Add(time.Duration(i+10) * time.Second)}))
	}
	list := func(query string) []history.Message {
		w := httptest.NewRecorder()
		historyHandler(w, httptest.NewRequest(http.MethodGet, "/history?"+query, nil))
		var out []history.Message
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return out
	}
	require.Len(t, list("limit=2"), 2)
	got := list("limit=2&every_peer=1")
	require.Len(t, got, 3)
	require.Equal(t, "last", got[0].Text)
}
