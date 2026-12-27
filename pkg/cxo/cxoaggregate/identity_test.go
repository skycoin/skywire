// Regression tests for #4569 and #4168. The service key is required, and the built node
// must present the PK that key derives.
package cxoaggregate

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
	"github.com/skycoin/skywire/pkg/logging"
)

const testTimeout = 30 * time.Second

// newTestClient brings up an in-process dmsg environment and returns a
// client under the given keypair.
func newTestClient(t *testing.T, pk cipher.PubKey, sk cipher.SecKey) *dmsg.Client {
	t.Helper()
	env := dmsgtest.NewEnv(t, testTimeout)
	require.NoError(t, env.Startup(0, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)
	c, err := env.NewClientWithKeys(pk, sk, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)
	return c
}

// TestNewBindsServiceIdentity checks that the node presents the service's own PK, not a
// random one.
func TestNewBindsServiceIdentity(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	dmsgC := newTestClient(t, pk, sk)

	c, err := New(dmsgC, sk, 50, Options{
		InMemoryDB: true,
		Logger:     logging.MustGetLogger("cxoaggregate-test"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() }) //nolint:errcheck

	require.Equal(t, pk, c.FeedPK(),
		"the aggregator's CXO node must present the configured service PK; a mismatch is what every gated visor rejects")
	require.Equal(t, pk, cipher.PubKey(c.Node().ID()))
}

// TestNewRejectsZeroSecKey checks that a zero key is a startup error, not a silent
// random keypair.
func TestNewRejectsZeroSecKey(t *testing.T) {
	_, err := New(nil, cipher.SecKey{}, 50, Options{InMemoryDB: true})
	require.ErrorIs(t, err, ErrNoServiceKey)
}

// TestNewRejectsZeroPort pins the other required argument: a zero DMSG
// port would listen where no visor announces.
func TestNewRejectsZeroPort(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	_, err := New(nil, sk, 0, Options{InMemoryDB: true})
	require.Error(t, err)
}

// TestNodeConfigHookCannotUnbindIdentity checks that the NodeConfig hook cannot undo the
// identity binding.
func TestNodeConfigHookCannotUnbindIdentity(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	dmsgC := newTestClient(t, pk, sk)

	c, err := New(dmsgC, sk, 50, Options{
		InMemoryDB: true,
		Logger:     logging.MustGetLogger("cxoaggregate-test"),
		NodeConfig: func(cfg *node.Config) {
			cfg.SecKey = skycipher.SecKey{}
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() }) //nolint:errcheck

	require.Equal(t, pk, c.FeedPK(), "NodeConfig must not be able to unbind the service identity")
}

// TestTwoCoresShareOneDmsgClient guards #4152, where a second aggregator in a process
// failed with "address already in use" on the default listeners.
func TestTwoCoresShareOneDmsgClient(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	dmsgC := newTestClient(t, pk, sk)

	first, err := New(dmsgC, sk, 50, Options{InMemoryDB: true, Logger: logging.MustGetLogger("agg-1")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() }) //nolint:errcheck

	second, err := New(dmsgC, sk, 69, Options{InMemoryDB: true, Logger: logging.MustGetLogger("agg-2")})
	require.NoError(t, err, "a second aggregator on the same client must construct")
	t.Cleanup(func() { _ = second.Close() }) //nolint:errcheck

	require.Equal(t, first.FeedPK(), second.FeedPK(),
		"both aggregators of one service present that service's PK")
}
