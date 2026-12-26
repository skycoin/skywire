// Package handshake tests of the error wrapper, the port checker adapter and the responder
// rejection path.
package handshake

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

func TestErrorAndIsHandshakeError(t *testing.T) {
	err := Error("boom")
	require.Equal(t, "handshake failed: boom", err.Error())
	require.True(t, IsHandshakeError(err))

	// A plain error is not a handshake Error.
	require.False(t, IsHandshakeError(errors.New("boom")))
	require.False(t, IsHandshakeError(nil))
}

func TestMakeF2PortChecker(t *testing.T) {
	// The adapter forwards the frame's destination port to the checker.
	var seen uint16
	checker := MakeF2PortChecker(func(port uint16) error {
		seen = port
		if port == 0 {
			return errors.New("port 0 refused")
		}
		return nil
	})

	require.NoError(t, checker(Frame2{DstAddr: dmsg.Addr{Port: 42}}))
	require.EqualValues(t, 42, seen)

	require.Error(t, checker(Frame2{DstAddr: dmsg.Addr{Port: 0}}))
}

// TestResponderRejection checks that a failing CheckF2 sends the error in frame3 and both
// sides get a handshake Error.
func TestResponderRejection(t *testing.T) {
	initPK, initSK, err := cipher.GenerateDeterministicKeyPair([]byte("reject-init"))
	require.NoError(t, err)
	respPK, _, err := cipher.GenerateDeterministicKeyPair([]byte("reject-resp"))
	require.NoError(t, err)

	iAddr := dmsg.Addr{PK: initPK, Port: 10}
	rAddr := dmsg.Addr{PK: respPK, Port: 11}

	initC, respC := bufferedPipe()
	deadline := time.Now().Add(Timeout)

	respErrCh := make(chan error, 1)
	go func() {
		respHS := ResponderHandshake(func(Frame2) error {
			return errors.New("policy: port closed")
		})
		_, _, e := respHS(respC, deadline)
		respErrCh <- e
	}()

	initHS := InitiatorHandshake(initSK, iAddr, rAddr)
	_, _, initErr := initHS(initC, deadline)
	require.Error(t, initErr)
	require.True(t, IsHandshakeError(initErr))

	require.Error(t, <-respErrCh)

	require.NoError(t, initC.Close())
	require.NoError(t, respC.Close())
}
