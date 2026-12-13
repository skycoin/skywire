package visor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// groupHistoryStub answers GroupHistory only; any other call panics.
type groupHistoryStub struct {
	visorapi.API
	stored []visorapi.GroupMessage
}

func (s groupHistoryStub) GroupHistory(string, int) ([]visorapi.GroupMessage, error) {
	return s.stored, nil
}

func TestUI2GroupMsgsWithHistory(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	at := func(h int, text string) visorapi.GroupMessage {
		return visorapi.GroupMessage{GroupID: "g", SenderPK: pk, Text: text, TS: time.Date(2026, 12, h, 12, 0, 0, 0, time.UTC)}
	}
	stored := []visorapi.GroupMessage{at(1, "old"), at(10, "stored and live")}
	// The inbox lists by arrival: a backfilled old message came in last.
	inbox := []visorapi.GroupMessage{at(10, "stored and live"), at(13, "today"), at(2, "backfilled")}

	got := ui2GroupMsgsWithHistory(groupHistoryStub{stored: stored}, "g", inbox)
	var texts []string
	for _, m := range got {
		texts = append(texts, m.Text)
	}
	require.Equal(t, []string{"old", "backfilled", "stored and live", "today"}, texts)
}
