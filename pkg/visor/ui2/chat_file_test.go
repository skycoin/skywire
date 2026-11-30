package ui2

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestChatFileRefused: a file refused for its size names the limit, and one
// refused for a full disk says so, in place of hanging as a bare card.
func TestChatFileRefused(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	ms, err := ParseChatHistory([]byte(`[
		{"peer":"` + peer.Hex() + `","from":"` + peer.Hex() + `","text":"big","timestamp":"2026-11-30T10:00:01Z","id":"1",
		 "file_name":"movie.mkv","file_size":209715200,"file_status":"refused-size","file_limit":104857600},
		{"peer":"` + peer.Hex() + `","from":"` + peer.Hex() + `","text":"more","timestamp":"2026-11-30T10:00:02Z","id":"2",
		 "file_name":"a.zip","file_size":5,"file_status":"refused-full"}]`))
	require.NoError(t, err)
	c := ChatOf(Chat{PK: pk.Hex(), Peer: peer.Hex(), Voice: Voice{Off: true}, History: true}, ms)
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, "refused: larger than 100 MB")
	require.Contains(t, out, "refused: storage for received files is full")
}
