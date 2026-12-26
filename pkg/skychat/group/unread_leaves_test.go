// Package group pkg/skychat/group/unread_leaves_test.go c3-app-chat
package group

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// TestMessageBeforeItsKey: a message whose key comes later is shown then, once,
// and a bad copy at its path does not hide it.
func TestMessageBeforeItsKey(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	author, authorSK := cipher.GenerateKeyPair()
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	s := newRosterSession(t, me, sk, Record{OwnerPK: me, Role: RoleOwner, Mode: ModePrivate,
		AESKey: oldKey, Members: []cipher.PubKey{me, author}})
	s.dedup = newRecentSet(0)
	var shown []string
	s.handler = func(_ string, _ cipher.PubKey, m Message) { shown = append(shown, m.Text) }

	msg := Message{SenderPK: author, TS: time.Now().UTC()}
	var err error
	msg.Ciphertext, msg.Nonce, err = Encrypt(newKey, []byte("hello"))
	require.NoError(t, err)
	require.NoError(t, SignMessage(&msg, authorSK))
	body, err := json.Marshal(msg)
	require.NoError(t, err)
	forged := msg
	forged.Signature = cipher.Sig{1}
	forgedBody, err := json.Marshal(forged)
	require.NoError(t, err)

	path := messagePath(author, msg.TS, 1)
	send := func(b []byte) { s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: b}}, author) }
	send(forgedBody)
	send(body)
	send(body)
	require.Empty(t, shown)
	require.Len(t, s.unread.leaves, 1)
	s.onUpdate([]treestore.UpdateEvent{{Path: heartbeatPath(author), Value: body}}, author)
	require.Len(t, s.unread.leaves, 1)

	s.membersMu.Lock()
	require.True(t, s.cfg.Record.installKey(1, newKey, time.Now().UTC(), time.Now().UTC()))
	s.membersMu.Unlock()
	s.drainDeferredGossip()
	send(body)
	require.Equal(t, []string{"hello"}, shown)
}
