// Package commands cmd/apps/skynet-client/commands/options_test.go c4-app-skynet
package commands

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

// Two forwards run in one visor process, so the second must not change the first.
func TestOptionsAreSeparate(t *testing.T) {
	parse := func(args ...string) options {
		var o options
		fs := pflag.NewFlagSet("skynet-client", pflag.ContinueOnError)
		o.bind(fs)
		require.NoError(t, fs.Parse(args))
		return o
	}
	first := parse("--srv", "a", "--min-hops", "2")
	second := parse("--srv", "b", "--direct")

	require.Equal(t, 2, first.minHops)
	require.False(t, first.direct)
	require.Equal(t, "a", first.srv)
	require.Zero(t, second.minHops)
	require.Equal(t, -1, second.spares)
	require.Empty(t, opts.srv)
}

func TestTransportDefault(t *testing.T) {
	for _, tc := range []struct {
		o    options
		want string
	}{
		{options{}, "auto"},
		{options{minHops: 2}, "skynet"},
		{options{transport: "dmsg", direct: true}, "dmsg"},
	} {
		got, err := tc.o.transportDefault()
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}
