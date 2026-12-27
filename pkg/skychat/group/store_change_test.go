// Package group pkg/skychat/group/store_change_test.go c3-app-chat
package group

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestAddMemberAtOnceKeepsAll(t *testing.T) {
	me := mustPK(t)
	m := newStateTestManager(t, me)
	seedRecord(t, m, "g", me, []cipher.PubKey{me}, StatusActive)
	var wg sync.WaitGroup
	for range 20 {
		pk := mustPK(t)
		wg.Go(func() {
			if _, err := m.AddMember("g", pk); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	r, _, err := m.store.Get("g")
	require.NoError(t, err)
	require.Len(t, r.Members, 21)
}

func TestKeysKeepAfterRejoin(t *testing.T) {
	old, older, fresh := sealTestKey(1), sealTestKey(2), sealTestKey(3)
	held := Record{AESKey: old, KeyEpoch: 4, KeyRing: []GroupKey{{Epoch: 3, Key: older}}}

	r := Record{AESKey: fresh, KeyEpoch: 5}
	r.keysKeep(&held)
	require.Equal(t, [][]byte{fresh, old, older}, r.DecryptionKeys())
	require.Equal(t, uint64(5), r.KeyEpoch)

	r = Record{}
	r.keysKeep(&held)
	require.Equal(t, [][]byte{old, older}, r.DecryptionKeys(), "a legacy invite brings no key")

	r = Record{AESKey: fresh}
	r.keysKeep(nil)
	require.Equal(t, fresh, r.AESKey)
}
