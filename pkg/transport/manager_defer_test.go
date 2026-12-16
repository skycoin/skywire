package transport

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	types "github.com/skycoin/skywire/pkg/transport/types"
)

// A deferred client is neither listed nor known until it starts, so the
// reach declaration and the autoconnect phases leave its type out.
func TestManagerClientDeferToDial(t *testing.T) {
	// A type the empty factory cannot make, so starting it binds nothing.
	const deferred = types.Type("deferred-test")
	tm := newTestManager(t)
	tm.ClientDeferToDial(context.Background(), deferred, 0)
	require.False(t, tm.KnownNetwork(deferred))
	require.NotContains(t, tm.Networks(), deferred)
	require.True(t, tm.clientIsDeferred(deferred))

	require.True(t, tm.ClientStartDeferred(deferred))
	require.False(t, tm.clientIsDeferred(deferred))
	require.False(t, tm.ClientStartDeferred(deferred))
}

func TestManagerSaveTransportUnknownTypeNotDeferred(t *testing.T) {
	tm := newTestManager(t)
	_, err := tm.saveTransportInternal(context.Background(), tm.Conf.PubKey, types.SUDPH, LabelUser, SaveTransportOptions{})
	require.ErrorIs(t, err, ErrUnknownNetwork)
}
