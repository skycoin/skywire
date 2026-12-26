// Package dmsg pkg/dmsg/dmsg/dial_via_test.go c1-net-dmsg
package dmsg

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestDialStreamVia_PinIsBindingWithoutARelay checks that an unresolvable pin fails instead
// of dialing through another server.
func TestDialStreamVia_PinIsBindingWithoutARelay(t *testing.T) {
	c, _ := newLocalRelayTestClient(t, "pin-no-relay", false, 0)
	defer c.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pinned, _ := cipher.GenerateKeyPair()
	dst, _ := cipher.GenerateKeyPair()

	_, err := c.DialStreamVia(ctx, pinned, Addr{PK: dst, Port: 80})
	require.Error(t, err)
	require.Contains(t, err.Error(), "pin via dmsg server")
	require.Contains(t, err.Error(), pinned.String())
}

// TestDialStreamVia_RelayAttachedFallsThroughToTheRelay checks that an attached client, with
// empty discovery, still reaches a pinned destination via its relay.
func TestDialStreamVia_RelayAttachedFallsThroughToTheRelay(t *testing.T) {
	sock := shortSocketPath(t)
	lis, err := net.Listen("unix", sock)
	require.NoError(t, err)

	relay, _ := newLocalRelayTestClient(t, "pin-acceptor", false, DefaultClientMaxRelayedStreams)
	defer relay.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		_ = relay.ServeLocalRelay(ctx, lis, 70, nil) //nolint:errcheck
	}()

	attach := func(name string) (*Client, cipher.PubKey) {
		t.Helper()
		c, pk := newLocalRelayTestClient(t, name, true, 0)
		t.Cleanup(func() { _ = c.Close() }) //nolint:errcheck
		_, aerr := c.AttachLocalRelay(ctx, "unix", sock)
		require.NoError(t, aerr)
		go c.Serve(ctx)
		select {
		case <-c.Ready():
		case <-ctx.Done():
			t.Fatalf("%s never attached", name)
		}
		return c, pk
	}

	dst, dstPK := attach("pin-dst")
	src, srcPK := attach("pin-src")

	dstLis, err := dst.Listen(80)
	require.NoError(t, err)

	accepted := make(chan cipher.PubKey, 1)
	go func() {
		s, aerr := dstLis.AcceptStream()
		if aerr != nil {
			close(accepted)
			return
		}
		accepted <- s.RawRemoteAddr().PK
		_ = s.Close() //nolint:errcheck
	}()

	// A server PK in no discovery — which, for an attached client, is every
	// server PK: its discovery has no entries at all.
	pinned, _ := cipher.GenerateKeyPair()

	stream, err := src.DialStreamVia(ctx, pinned, Addr{PK: dstPK, Port: 80})
	require.NoError(t, err, "the relay reaches the destination; the pin must not block that")
	defer stream.Close() //nolint:errcheck
	require.Equal(t, dstPK, stream.RawRemoteAddr().PK)

	select {
	case pk, ok := <-accepted:
		require.True(t, ok, "destination failed to accept")
		require.Equal(t, srcPK, pk, "the destination must see the attached client's own key")
	case <-ctx.Done():
		t.Fatal("destination never accepted the stream")
	}
}
