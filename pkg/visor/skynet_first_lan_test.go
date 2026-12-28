//go:build !mobile

// Package visor pkg/visor/skynet_first_lan_test.go
package visor

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestSkynetDialLooksForPeerOnLAN: scp, cat and the Files page ask whether a peer without a
// transport is on this visor's network before they dial skynet, as pty does.
func TestSkynetDialLooksForPeerOnLAN(t *testing.T) {
	dials := map[string]func(*Visor, context.Context, cipher.PubKey) error{
		"files": func(v *Visor, _ context.Context, pk cipher.PubKey) error {
			local, _ := cipher.GenerateKeyPair()
			hv := &Hypervisor{c: visorconfig.HypervisorConfig{PK: local}, visor: v, logger: logging.MustGetLogger("test")}
			_, _, err := hv.fileSessionDial(fileSessionKey{pk: pk})
			return err
		},
		"scp": func(v *Visor, ctx context.Context, pk cipher.PubKey) error {
			_, err := v.dialSCPSkynet(ctx, pk, 22)
			return err
		},
		"cat": func(v *Visor, ctx context.Context, pk cipher.PubKey) error {
			_, _, err := v.dialCatRemote(ctx, visorapi.VisorCatTransportAuto, pk, 22, 1)
			return err
		},
	}
	for name, dial := range dials {
		t.Run(name, func(t *testing.T) {
			ar := addrresolver.NewMockAPIClient(t)
			ar.On("Resolve", mock.Anything, "stcpr", mock.Anything).
				Return(addrresolver.VisorData{RemoteAddr: "203.0.113.7:7777"}, nil).Once()
			ar.On("LocalPublicIP").Return("198.51.100.2")
			pk, sk := cipher.GenerateKeyPair()
			tm, err := transport.NewManager(nil, ar, nil, &transport.ManagerConfig{PubKey: pk, SecKey: sk, DiscoveryClient: transport.NewDiscoveryMock()}, network.ClientFactory{})
			require.NoError(t, err)

			appnet.ClearNetworkers()
			defer appnet.ClearNetworkers()
			nw := &appnet.MockNetworker{}
			nw.On("DialContext", mock.Anything, mock.Anything).Return(nil, errors.New("no route"))
			require.NoError(t, appnet.AddNetworker(appnet.TypeSkynet, nw))

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			remote, _ := cipher.GenerateKeyPair()
			require.Error(t, dial(&Visor{tpM: tm}, ctx, remote))
		})
	}
}
