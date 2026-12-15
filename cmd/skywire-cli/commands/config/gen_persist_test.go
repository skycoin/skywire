package cliconfig

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	tspec "github.com/skycoin/skywire/pkg/transport/spec"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// A regen keeps the persistent transports set at runtime. A WebSocket one comes
// from WSPEERS and is kept only while WSPEERS still names it.
func TestRegenKeepsPersistentTransports(t *testing.T) {
	restoreRegen, restoreOld, restoreConf, restoreWS := regenerate, oldConfCache, conf, wsPeers
	t.Cleanup(func() { regenerate, oldConfCache, conf, wsPeers = restoreRegen, restoreOld, restoreConf, restoreWS })

	stcpr, _ := cipher.GenerateKeyPair()
	gone, _ := cipher.GenerateKeyPair()
	kept, _ := cipher.GenerateKeyPair()
	regenerate = true
	oldConfCache = &visorconfig.V1{PersistentTransports: []tspec.PersistentTransports{
		{PK: stcpr, NetType: tptypes.STCPR},
		{PK: gone, NetType: tptypes.WS},
		{PK: kept, NetType: tptypes.WS},
	}}
	conf = new(visorconfig.V1)
	wsPeers = kept.Hex() + "@ws://node.local:8000/tp/ws"

	keepPersistentTransports()
	configureWSPeers(logging.MustGetLogger("test"))
	require.Equal(t, []tspec.PersistentTransports{
		{PK: stcpr, NetType: tptypes.STCPR},
		{PK: kept, NetType: tptypes.WS},
	}, conf.PersistentTransports)
}

func TestKeepPtyKeyAccessOnRegen(t *testing.T) {
	restoreRegen, restoreOld, restoreConf := regenerate, oldConfCache, conf
	t.Cleanup(func() { regenerate, oldConfCache, conf = restoreRegen, restoreOld, restoreConf })
	pk, _ := cipher.GenerateKeyPair()
	entries := []visorconfig.PtyKeyAccess{{PK: pk, Root: "/srv/share"}}
	regenerate = true
	oldConfCache = &visorconfig.V1{Pty: &visorconfig.Pty{KeyAccess: entries}}
	conf = &visorconfig.V1{Pty: &visorconfig.Pty{}}

	keepPtyKeyAccess()
	require.Equal(t, entries, conf.Pty.KeyAccess)
}

// The operator's own keys have no skywire.conf variable, so a regen keeps them.
func TestKeepUserKeysOnRegen(t *testing.T) {
	restoreRegen, restoreOld, restoreConf := regenerate, oldConfCache, conf
	t.Cleanup(func() { regenerate, oldConfCache, conf = restoreRegen, restoreOld, restoreConf })
	pk, _ := cipher.GenerateKeyPair()
	keys := []cipher.PubKey{pk}
	regenerate = true
	oldConfCache = &visorconfig.V1{
		UserSurveyWhitelist: keys,
		Routing:             &visorconfig.Routing{UserRouteSetupNodes: keys},
		Transport:           &visorconfig.Transport{UserTransportSetupPKs: keys},
	}
	conf = &visorconfig.V1{Routing: &visorconfig.Routing{}, Transport: &visorconfig.Transport{}}

	keepUserKeys()
	require.Equal(t, keys, conf.UserSurveyWhitelist)
	require.Equal(t, keys, conf.Routing.UserRouteSetupNodes)
	require.Equal(t, keys, conf.Transport.UserTransportSetupPKs)
}
