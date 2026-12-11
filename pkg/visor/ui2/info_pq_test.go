package ui2

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// The overview shows the PQ binding row once the visor reports it, and an
// alert with the reason when the binding is refused.
func TestOverviewPQBinding(t *testing.T) {
	ctx := With(context.Background(), Page{Base: "./", Lang: "en"}, NewCatalog(Translations()))
	i := Info{Sum: visorapi.Summary{Health: &visorapi.HealthInfo{}}}
	require.Empty(t, i.pqBindingHealth())
	var out bytes.Buffer
	require.NoError(t, overview(i).Render(ctx, &out))
	require.NotContains(t, out.String(), "Post-quantum binding", "a visor that predates the status shows no row")

	for state, want := range map[string]string{
		visorapi.PQBindingStateBound:     "ok",
		visorapi.PQBindingStatePending:   "wait",
		visorapi.PQBindingStateRebinding: "wait",
		visorapi.PQBindingStateRefused:   "bad",
	} {
		i.Sum.Health.PQBinding = &visorapi.PQBindingStatus{State: state, Reason: "no recovery seed in the config matches it"}
		require.Equal(t, want, HealthClass(i.pqBindingHealth()), state)
		out.Reset()
		require.NoError(t, overview(i).Render(ctx, &out))
		require.Contains(t, out.String(), "Post-quantum binding")
		var refused bool
		for _, a := range i.Alerts(ctx) {
			if bytes.Contains([]byte(a.Text), []byte("no recovery seed in the config matches it")) {
				refused = true
				require.True(t, a.Warn)
			}
		}
		require.Equal(t, state == visorapi.PQBindingStateRefused, refused, state)
	}
}
