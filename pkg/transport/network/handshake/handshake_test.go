// Package handshake pkg/transport/network/handshake/handshake_test.go c2-net-transport
package handshake

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

const (
	port1 = 10
	port2 = 11
)

// bufferedPipe returns a buffered in-memory conn pair. A raw net.Pipe deadlocks, as
// json.Decoder never reads the newline json.Encoder writes.
func bufferedPipe() (net.Conn, net.Conn) {
	x, p1 := net.Pipe()
	y, p2 := net.Pipe()
	go func() { _, _ = io.Copy(p2, p1) }() //nolint:errcheck // pump until pipe close
	go func() { _, _ = io.Copy(p1, p2) }() //nolint:errcheck // pump until pipe close
	return x, y
}

func TestHandshake(t *testing.T) {
	type hsResult struct {
		lAddr dmsg.Addr
		rAddr dmsg.Addr
		err   error
	}

	for i := range byte(64) {
		initPK, initSK, err := cipher.GenerateDeterministicKeyPair(append([]byte("init"), i))
		require.NoError(t, err)

		respPK, _, err := cipher.GenerateDeterministicKeyPair(append([]byte("resp"), i))
		require.NoError(t, err)

		iAddr := dmsg.Addr{PK: initPK, Port: port1}
		rAddr := dmsg.Addr{PK: respPK, Port: port2}

		initC, respC := bufferedPipe()

		deadline := time.Now().Add(Timeout)

		respCh := make(chan hsResult, 1)

		go func() {
			defer close(respCh)

			respHS := ResponderHandshake(func(f2 Frame2) error {
				if f2.SrcAddr.PK != initPK {
					return errors.New("unexpected src addr pk")
				}
				if f2.DstAddr.PK != respPK {
					return errors.New("unexpected dst addr pk")
				}
				return nil
			})

			lAddr, rAddr, err := respHS(respC, deadline)
			respCh <- hsResult{lAddr: lAddr, rAddr: rAddr, err: err}
		}()

		initHS := InitiatorHandshake(initSK, iAddr, rAddr)

		var initR hsResult
		initR.lAddr, initR.rAddr, initR.err = initHS(initC, deadline)

		assert.NoError(t, err)
		assert.Equal(t, initR.lAddr, iAddr)
		assert.Equal(t, initR.rAddr, rAddr)

		rr := <-respCh

		assert.NoError(t, rr.err)
		assert.Equal(t, rr.lAddr, rAddr)
		assert.Equal(t, rr.rAddr, iAddr)

		assert.NoError(t, initC.Close())
		assert.NoError(t, respC.Close())
	}
}

// chunkedReader returns one fixed-size chunk per Read, as cmux's sniff replay can.
type chunkedReader struct {
	data  []byte
	chunk int
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := min(min(c.chunk, len(c.data)), len(p))
	copy(p, c.data[:n])
	c.data = c.data[n:]
	return n, nil
}

// TestReadFrame0Chunked checks that frame0 split across reads still parses, as it does on
// cmux visors.
func TestReadFrame0Chunked(t *testing.T) {
	for _, chunk := range []int{1, 8, len(Message), len(Message) + 5} {
		r := &chunkedReader{data: []byte(Message), chunk: chunk}
		require.NoError(t, readFrame0(r), "chunk size %d", chunk)
	}
}
