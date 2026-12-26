// Package network pkg/transport/network/samelan.go c2-net-transport
package network

import (
	"context"

	"github.com/skycoin/skywire/pkg/netutil"
)

type sameLANKey struct{}

// WithSameLAN marks a dial to a peer found on our LAN, so our subnets are tried first even
// when a VPN gives a different public IP.
func WithSameLAN(ctx context.Context) context.Context {
	return context.WithValue(ctx, sameLANKey{}, true)
}

func onSameLAN(ctx context.Context) bool {
	v, _ := ctx.Value(sameLANKey{}).(bool) //nolint:errcheck // absent means false
	return v
}

// localNetworks is netutil.LocalNetworks, replaced in tests.
var localNetworks = netutil.LocalNetworks
