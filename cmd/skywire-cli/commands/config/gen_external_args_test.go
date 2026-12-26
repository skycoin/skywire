// Package cliconfig cmd/skywire-cli/commands/config/gen_external_args_test.go c4-vis-cli
package cliconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExternalSkysocksArgs(t *testing.T) {
	for _, c := range []struct{ old, want []string }{
		{[]string{"app", "skysocks"}, []string{"app", "skysocks", "serve"}},
		{[]string{"app", "skysocks", "--whitelist", "x"}, []string{"app", "skysocks", "serve", "--whitelist", "x"}},
		{[]string{"app", "skysocks", "serve", "--whitelist", "x"}, []string{"app", "skysocks", "serve", "--whitelist", "x"}},
		{[]string{"app", "skysocks-client"}, []string{"app", "skysocks-client"}},
		{[]string{"--whitelist", "x"}, []string{"--whitelist", "x"}},
	} {
		require.Equal(t, c.want, externalSkysocksArgs(c.old))
	}
}
