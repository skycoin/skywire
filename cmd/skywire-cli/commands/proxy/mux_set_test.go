// Package skysocksc cmd/skywire-cli/commands/proxy/mux_set_test.go c4-vis-cli
package skysocksc

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/routing"
)

// After a failed add the present legs may be all that carries the session.
func TestReconcileLegsKeepsLegsAfterFailedAdd(t *testing.T) {
	visor := &pinStub{legs: []string{uuid.NewString()}, addErr: errors.New("no route")}
	hops := []routing.Hop{{TpID: uuid.New()}}
	res, err := reconcileLegs(visor, "skysocks-client", 0, []routePair{{Forward: hops, Reverse: hops}}, true)
	require.NoError(t, err)
	require.Equal(t, 1, res.failed)
	require.Zero(t, visor.removes)

	_, err = reconcileLegs(visor, "skysocks-client", 0, nil, true)
	require.Error(t, err)
	require.Zero(t, visor.removes)
	_, err = reconcileLegs(visor, "skysocks-client", 0, nil, false)
	require.NoError(t, err)
}
