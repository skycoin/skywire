package clidmsg

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type visorSCPFake struct {
	stopped   chan struct{}
	cancelErr error
	gotID     string
}

func (f *visorSCPFake) VisorSCP(visorapi.VisorSCPRequest) error {
	<-f.stopped
	return errors.New("transfer canceled")
}

func (f *visorSCPFake) VisorSCPCancel(id string) error {
	f.gotID = id
	if f.cancelErr == nil {
		close(f.stopped)
	}
	return f.cancelErr
}

func TestVisorSCPInterruptible(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	f := &visorSCPFake{stopped: make(chan struct{})}
	err := visorSCPInterruptible(ctx, f, visorapi.VisorSCPRequest{ID: "a"})
	require.ErrorContains(t, err, "transfer canceled")
	require.Equal(t, "a", f.gotID)

	// A visor without VisorSCPCancel keeps copying, and the user is told.
	f = &visorSCPFake{stopped: make(chan struct{}), cancelErr: errors.New("can't find method")}
	defer close(f.stopped)
	err = visorSCPInterruptible(ctx, f, visorapi.VisorSCPRequest{ID: "b"})
	require.ErrorContains(t, err, "may still be copying")
}
