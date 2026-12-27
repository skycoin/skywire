// Package regcxo pins the aggregator to the AR's SecKey. With a random key, gated visors
// silently reject the subscribe while HTTP/UDP hides it (#4168, #4569).
package regcxo

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoaggregate"
	"github.com/skycoin/skywire/pkg/deployment/ar/arfeed"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

type nopSink struct{}

func (nopSink) IngestBindFromCXO(_ context.Context, _ cipher.PubKey, _ types.Type, _ addrresolver.LocalAddresses) {
}

func (nopSink) IngestReachFromCXO(_ cipher.PubKey, _ arfeed.ReachDecl) {}

// TestAggregatorPresentsServiceIdentity: the aggregator's CXO node must
// advertise the AR's own PK on every handshake.
func TestAggregatorPresentsServiceIdentity(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()

	env := dmsgtest.NewEnv(t, 30*time.Second)
	require.NoError(t, env.Startup(0, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)
	dmsgC, err := env.NewClientWithKeys(pk, sk, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)

	agg, err := New(dmsgC, sk, nopSink{}, Config{
		InMemoryDB: true,
		Logger:     logging.MustGetLogger("ar-bind-cxo-test"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = agg.Close() }) //nolint:errcheck

	require.Equal(t, pk, agg.FeedPK(),
		"the AR-bind aggregator must present the AR's configured PK, not a random one")
}

// TestAggregatorRejectsZeroKey: a zero key must be a construction error,
// never a random identity.
func TestAggregatorRejectsZeroKey(t *testing.T) {
	_, err := New(nil, cipher.SecKey{}, nopSink{}, Config{InMemoryDB: true})
	require.ErrorIs(t, err, cxoaggregate.ErrNoServiceKey)
}
