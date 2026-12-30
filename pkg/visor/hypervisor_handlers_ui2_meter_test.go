package visor

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type ui2MeterAPI struct {
	visorapi.API
	network *visorapi.NetworkState
}

func (a *ui2MeterAPI) StateSnapshotProjected([]string) (*visorapi.StateSnapshot, error) {
	return &visorapi.StateSnapshot{Network: a.network}, nil
}

func (a *ui2MeterAPI) NetworkSet(in visorapi.NetworkSettings) error {
	a.network.MeteredMode = *in.MeteredMode
	return nil
}

func TestUI2Meter(t *testing.T) {
	api := &ui2MeterAPI{network: &visorapi.NetworkState{Metered: true, MeteredMode: visorapi.ModeLean}}
	at := newUI2FakeServer(t, api) + "/settings/meter"
	_, body := ui2HX(t, http.MethodGet, at, "", "")
	require.Contains(t, body, " checked")
	require.Contains(t, body, "saving data now")

	const form = "application/x-www-form-urlencoded"
	_, body = ui2HX(t, http.MethodPut, at, form, "")
	require.Equal(t, visorapi.ModeNormal, api.network.MeteredMode)
	require.NotContains(t, body, " checked")
	require.Contains(t, body, "Saved.")

	_, body = ui2HX(t, http.MethodPut, at, form, "saving=1")
	require.Equal(t, visorapi.ModeLean, api.network.MeteredMode)
	require.Contains(t, body, " checked")

	api.network = nil
	_, body = ui2HX(t, http.MethodGet, at, "", "")
	require.Contains(t, body, "too old")
}
