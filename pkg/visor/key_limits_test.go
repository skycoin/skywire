package visor

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func keyLimitsVisor(t *testing.T, hypervisors, whitelist []cipher.PubKey, limited ...cipher.PubKey) *Visor {
	t.Helper()
	pk, _ := cipher.GenerateKeyPair()
	conf := &visorconfig.V1{Common: &visorconfig.Common{PK: pk}, Hypervisors: hypervisors, Pty: &visorconfig.Pty{Whitelist: whitelist}}
	for _, key := range limited {
		conf.Pty.KeyAccess = append(conf.Pty.KeyAccess, visorconfig.PtyKeyAccess{PK: key, Root: "/srv"})
	}
	return &Visor{conf: conf, initLock: new(sync.RWMutex), log: logging.MustGetLogger("test"), peerWhitelist: newPeerWhitelist(conf)}
}

func TestLimitedKeyDoesNotManage(t *testing.T) {
	limited, _ := cipher.GenerateKeyPair()
	full, _ := cipher.GenerateKeyPair()
	v := keyLimitsVisor(t, nil, []cipher.PubKey{limited, full}, limited)
	require.True(t, whitelisted(t, v.peerWhitelist, limited))
	require.False(t, whitelisted(t, v.managerWhitelist(), limited))
	require.True(t, whitelisted(t, v.managerWhitelist(), full))
	v.conf.Pty.KeyAccess = nil
	require.True(t, whitelisted(t, v.managerWhitelist(), limited), "the limits are read live")
	require.Nil(t, v.unlimitedOnly(nil), "no whitelist still means nobody")
}

func TestVouchedKeysLeaveWithHypervisor(t *testing.T) {
	first, _ := cipher.GenerateKeyPair()
	second, _ := cipher.GenerateKeyPair()
	shared, _ := cipher.GenerateKeyPair()
	only, _ := cipher.GenerateKeyPair()
	listed, _ := cipher.GenerateKeyPair()
	v := keyLimitsVisor(t, []cipher.PubKey{second}, []cipher.PubKey{listed})
	vouch := func(hvPK cipher.PubKey, pks ...cipher.PubKey) {
		link := newHVLink()
		link.hvPK = hvPK
		r := &RPC{visor: v, log: v.log, link: link}
		require.NoError(t, r.AddPtyWhitelist(&visorapi.AddPtyWhitelistIn{PKs: pks}, nil))
	}
	vouch(first, shared, only, listed, second)
	vouch(second, shared)
	require.True(t, whitelisted(t, v.peerWhitelist, only))

	v.dropPeerTrust(first)
	require.False(t, whitelisted(t, v.peerWhitelist, only))
	for _, pk := range []cipher.PubKey{shared, listed, second} {
		require.True(t, whitelisted(t, v.peerWhitelist, pk))
	}
}

func TestVouchingNeedsHypervisorLink(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	v := keyLimitsVisor(t, nil, nil)
	in := &visorapi.AddPtyWhitelistIn{PKs: []cipher.PubKey{pk}}
	require.ErrorIs(t, (&RPC{visor: v, log: v.log}).AddPtyWhitelist(in, nil), errVouchNotHypervisor)
	require.False(t, whitelisted(t, v.peerWhitelist, pk))
}
