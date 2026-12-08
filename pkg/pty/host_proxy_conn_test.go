//go:build !windows

package pty

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
)

func TestServeProxyConn_ProxiesToRemote(t *testing.T) {
	const port = uint16(22)
	env := dmsgtest.NewEnv(t, dmsgtest.DefaultTimeout)
	require.NoError(t, env.Startup(dmsgtest.DefaultTimeout, 2, 2, &dmsg.Config{MinSessions: 2}))
	t.Cleanup(env.Shutdown)
	dcA, dcB := env.AllClients()[0], env.AllClients()[1]

	wlA, _ := tempWhitelist(t, dcA)
	require.NoError(t, wlA.Add(dcB.LocalPK()))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hostA := NewHost(dcA, wlA)
	errA := make(chan error, 1)
	go func() { errA <- hostA.ListenAndServe(ctx, port) }()

	connB, connCLI := net.Pipe()
	defer connCLI.Close() //nolint:errcheck
	hostB := NewHost(dcB, NewMemoryWhitelist())
	go hostB.ServeProxyConn(ctx, connB, dcB.LocalPK(), false)

	ptyC, err := NewProxyClient(connCLI, dcA.LocalPK(), port)
	require.NoError(t, err)
	checkPty(t, ptyC, "Hello World!")

	cancel()
	require.NoError(t, <-errA)
}

func TestServeProxyConn_RefusesOwnKeyAndLocalPty(t *testing.T) {
	ownPK, _ := cipher.GenerateKeyPair()
	dialer := &fakeDialer{}
	host := NewHostWithDialer(nil, NewMemoryWhitelist(), dialer)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	connH, connC := net.Pipe()
	go host.ServeProxyConn(ctx, connH, ownPK, false)
	_, err := NewProxyClient(connC, ownPK, 22)
	require.ErrorContains(t, err, "rejected")
	require.Empty(t, dialer.calls, "an own-key target must be refused before any dial")

	connH, connC = net.Pipe()
	go host.ServeProxyConn(ctx, connH, ownPK, false)
	_, err = NewPtyClient(connC)
	require.Error(t, err, "a local pty must not be served on the visor RPC port")
}
