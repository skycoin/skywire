// Package cliresolver cmd/skywire-cli/commands/resolver/resolver_test.go c4-vis-cli
package cliresolver

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/proxyroute"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestResolverDialAddr(t *testing.T) {
	require.Equal(t, "127.0.0.1:4446", resolverDialAddr(nil, 4446))
	for listen, want := range map[string]string{
		"": "127.0.0.1:4446", "0.0.0.0:5000": "127.0.0.1:5000", ":5000": "127.0.0.1:5000", "[::]:5000": "127.0.0.1:5000", "192.168.1.5:4446": "192.168.1.5:4446",
	} {
		require.Equal(t, want, resolverDialAddr(&visorapi.EmbeddedProxyInfo{SocksAddr: listen}, 4446), listen)
	}
}

func TestResolverRulesStayApart(t *testing.T) {
	a := []proxyroute.Rule{{Suffix: "a.example", Upstream: "direct"}}
	b := []proxyroute.Rule{{Suffix: "b.example", Upstream: "none"}}
	d, s := resolverRulesOf(&visorapi.EmbeddedProxiesStatus{
		DmsgWeb: &visorapi.EmbeddedProxyInfo{UpstreamRules: a}, SkynetWeb: &visorapi.EmbeddedProxyInfo{UpstreamRules: b},
	})
	require.Equal(t, a, d)
	require.Equal(t, b, s)
	d, s = resolverRulesOf(&visorapi.EmbeddedProxiesStatus{SkynetWeb: &visorapi.EmbeddedProxyInfo{UpstreamRules: b}})
	require.Equal(t, b, d)
	require.Equal(t, b, s)
}
