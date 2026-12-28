// Package cxoaggregator tests that a second aggregator on one dmsg client accepts announces.
// Its CXO node must not bind the default TCP and RPC ports, which the first one holds (#4152).
package cxoaggregator

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

func TestTwoAggregatorsShareOneClientSecondAccepts(t *testing.T) {
	// 2 minutes because a contended CI runner can stall this dmsg and CXO chain well past 30s.
	// A passing run takes well under a second, so the long limit costs nothing.
	const timeout = 2 * time.Minute

	env := dmsgtest.NewEnv(t, timeout)
	require.NoError(t, env.Startup(0, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)

	tpdPK, tpdSK := cipher.GenerateKeyPair()
	visorPK, visorSK := cipher.GenerateKeyPair()
	remotePK, _ := cipher.GenerateKeyPair() // the transport's remote edge

	tpdClient, err := env.NewClientWithKeys(tpdPK, tpdSK, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err, "tpd dmsg client")
	visorClient, err := env.NewClientWithKeys(visorPK, visorSK, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err, "visor dmsg client")

	sink := &recordingSink{}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// FIRST aggregator: the port-50 telemetry feed. Grabs the node's default
	// TCP(:8870)/RPC(:8871) listeners in the pre-fix code.
	agg, err := New(tpdClient, tpdSK, sink, Config{
		DmsgPort: cxotransport.DefaultCXOPort,
		Logger:   logging.MustGetLogger("tpd-cxo-aggregator"),
	})
	require.NoError(t, err, "first aggregator (port %d)", cxotransport.DefaultCXOPort)
	require.Equal(t, tpdPK, agg.FeedPK(),
		"the aggregator must present TPD's configured PK — the one gated visors allowlist")
	t.Cleanup(func() { _ = agg.Close() }) //nolint:errcheck
	agg.Run(ctx)

	// The second aggregator is the tp-list feed on its own port. New fails here with
	// "address already in use" if its CXO node binds :8870 again.
	tplAgg, err := New(tpdClient, tpdSK, sink, Config{
		DmsgPort: skyenv.DmsgVisorTPListCXOPort,
		Logger:   logging.MustGetLogger("tpd-cxo-tplist-aggregator"),
	})
	require.NoError(t, err, "second aggregator (port %d) must construct on the shared client",
		skyenv.DmsgVisorTPListCXOPort)
	require.Equal(t, tpdPK, tplAgg.FeedPK(), "both aggregators present TPD's PK")
	t.Cleanup(func() { _ = tplAgg.Close() }) //nolint:errcheck
	tplAgg.Run(ctx)

	// Visor-side: a dedicated tp-list publisher on the matching port, under
	// the visor's own keypair (so reporter == feed PK).
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: visorClient}, visorSK, treestore.PubConfig{
		InMemoryDB:  true,
		BatchWindow: 5 * time.Millisecond,
		DmsgPort:    skyenv.DmsgVisorTPListCXOPort,
		Logger:      logging.MustGetLogger("visor-tplist-pub"),
	})
	require.NoError(t, err, "visor tp-list publisher")
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck

	// Publish the compact tp-list leaf (same wire shape as
	// manager.publishTPDList): one transport, remote edge + type.
	body, err := json.Marshal(struct {
		Version string                   `json:"version,omitempty"`
		Compact []transport.CompactEntry `json:"c"`
	}{
		Version: "v-test",
		Compact: []transport.CompactEntry{{Remote: remotePK, Type: tptypes.STCP}},
	})
	require.NoError(t, err)
	require.NoError(t, pub.Put("tp-list", body), "publish tp-list leaf")

	// Drive the announce loop by hand: dial the TPD's tp-list aggregator over
	// dmsg. Retry until the in-process dmsg session is bridgeable.
	deadline := time.Now().Add(timeout)
	for {
		actx, acancel := context.WithTimeout(ctx, 3*time.Second)
		err = pub.AnnounceTo(actx, tpdPK)
		acancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("visor could never announce its tp-list feed to the TPD: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// The second aggregator must accept the announce, fill the Root and reconcile the transport
	// into the sink, which proves it is listening on its dmsg port.
	wantID := transport.MakeTransportID(visorPK, remotePK, tptypes.STCP)
	require.Eventuallyf(t, func() bool {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		for _, rec := range sink.reconciles {
			if rec.reporter != visorPK {
				continue
			}
			for _, e := range rec.entries {
				if e.ID == wantID {
					return true
				}
			}
		}
		return false
	}, timeout, 100*time.Millisecond,
		"tp-list transport %s never reconciled through the second aggregator", wantID)
}
