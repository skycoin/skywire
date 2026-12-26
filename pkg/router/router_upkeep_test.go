package router

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport"
)

func TestWrapPayloadStopsAtTheControlBand(t *testing.T) {
	m := newRouteMux(logging.MustGetLogger("seq-test"), true)
	m.writeSeq.Store(muxCtrlSeqBase - 1)
	_, seq, err := m.wrapPayload(1, []byte("last"), uuid.Nil)
	require.NoError(t, err)
	require.Equal(t, muxCtrlSeqBase-1, seq)
	_, _, err = m.wrapPayload(1, []byte("one more"), uuid.Nil)
	require.ErrorIs(t, err, errDataSeqSpent)
}

// TestColdSnapshotWaiterCanLeave has one caller stuck in the first download.
func TestColdSnapshotWaiterCanLeave(t *testing.T) {
	c := newTPDSnapshotCache()
	started, release := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := c.snapshot(context.Background(), func(context.Context) ([]*transport.Entry, error) {
			close(started)
			<-release
			return nil, nil
		}, nil)
		first <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.snapshot(ctx, func(context.Context) ([]*transport.Entry, error) { return nil, nil }, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	close(release)
	require.NoError(t, <-first)
}
