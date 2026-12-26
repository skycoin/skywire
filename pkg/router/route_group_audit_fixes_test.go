package router

import (
	"encoding/binary"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// makeRawClosePacket builds a ClosePacket with any payload, even empty, as a hostile peer
// can, which routing.MakeClosePacket cannot since it always appends a code byte.
func makeRawClosePacket(id routing.RouteID, payload []byte) routing.Packet {
	p := make(routing.Packet, routing.PacketHeaderSize+len(payload))
	p[routing.PacketTypeOffset] = byte(routing.ClosePacket)
	binary.BigEndian.PutUint32(p[routing.PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(p[routing.PacketPayloadSizeOffset:], uint16(len(payload))) //nolint:gosec
	copy(p[routing.PacketPayloadOffset:], payload)
	return p
}

// TestHandlePacket_EmptyClosePayload_NoPanic checks an empty ClosePacket payload returns an
// error. It used to panic the router read loop and take down all routing.
func TestHandlePacket_EmptyClosePayload_NoPanic(t *testing.T) {
	rg := createRouteGroup(DefaultRouteGroupConfig())

	pkt := makeRawClosePacket(1, nil)
	require.Len(t, pkt, routing.PacketHeaderSize)
	require.Equal(t, routing.ClosePacket, pkt.Type())
	require.Empty(t, pkt.Payload())

	var err error
	require.NotPanics(t, func() { err = rg.handlePacket(pkt) })
	require.ErrorIs(t, err, errMalformedClosePacket)
}

// TestClose_ConcurrentRemoteClosed_NoPanic checks that two concurrent Close() calls after a
// remote close do not both close rg.closed and panic. closedOnce must serialize it.
func TestClose_ConcurrentRemoteClosed_NoPanic(t *testing.T) {
	rg := createRouteGroup(DefaultRouteGroupConfig())
	rg.setRemoteClosed() // make the isRemoteClosed() early-return path fire

	const n = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(n)
	for range n {
		go func() {
			defer wg.Done()
			<-start
			require.NotPanics(t, func() { rg.Close() }) //nolint:errcheck,gosec
		}()
	}
	close(start)
	wg.Wait()

	assert.True(t, rg.isClosed(), "rg.closed must be closed after Close()")
}

// TestClose_DeletesReverseRules checks that Close() removes the reverse/consume rules too,
// not only forward rules, or they leak until the keep-alive GC reaps them.
func TestClose_DeletesReverseRules(t *testing.T) {
	rg, _ := createTestRouteGroupWithBlockingTransport(t) // sets matching fwd+tps

	pk1, _ := cipher.GenerateKeyPair()
	pk2, _ := cipher.GenerateKeyPair()
	rvsRule := routing.ConsumeRule(DefaultRouteKeepAlive, 3, pk2, pk1, 2, 1)
	require.NoError(t, rg.rt.SaveRule(rvsRule))
	require.Equal(t, 2, rg.rt.Count()) // 1 fwd (from helper) + 1 reverse

	rg.mu.Lock()
	rg.legs[0].rvs = rvsRule
	rg.mu.Unlock()

	require.NoError(t, rg.Close())

	assert.Equal(t, 0, rg.rt.Count(), "both forward and reverse rules must be deleted on close")
}
