// Package dmsg pkg/dmsg/dmsg/relay_local.go c1-net-dmsg
//
// Local relay over a unix socket or loopback, for standalone processes. It is opt-in, gated
// by a 0600 socket or allow keys (required for TCP).
package dmsg

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// The local-attach hello tells the attacher the acceptor's key, which Noise XK needs up
// front. Local only, as skynet already knows it.
const (
	localRelayMagic       = "DRLY"
	localRelayHelloV1     = 1
	localRelayHelloLen    = len(localRelayMagic) + 1 + len(cipher.PubKey{}) + 2
	localRelayHelloIOTime = 10 * time.Second
)

// ErrLocalRelayHello means the conn did not start with a known hello, often because the
// path is not a relay acceptor.
var ErrLocalRelayHello = errors.New("dmsg: not a local dmsg relay acceptor")

// writeLocalRelayHello writes magic, version, the acceptor's PK and its relay port.
func writeLocalRelayHello(w io.Writer, pk cipher.PubKey, port uint16) error {
	b := make([]byte, 0, localRelayHelloLen)
	b = append(b, localRelayMagic...)
	b = append(b, localRelayHelloV1)
	b = append(b, pk[:]...)
	b = binary.BigEndian.AppendUint16(b, port)
	_, err := w.Write(b)
	return err
}

// readLocalRelayHello reads the preamble written by writeLocalRelayHello.
func readLocalRelayHello(r io.Reader) (cipher.PubKey, uint16, error) {
	var pk cipher.PubKey
	b := make([]byte, localRelayHelloLen)
	if _, err := io.ReadFull(r, b); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return pk, 0, fmt.Errorf("%w: short hello", ErrLocalRelayHello)
		}
		return pk, 0, err
	}
	if string(b[:len(localRelayMagic)]) != localRelayMagic {
		return pk, 0, fmt.Errorf("%w: bad magic", ErrLocalRelayHello)
	}
	if v := b[len(localRelayMagic)]; v != localRelayHelloV1 {
		return pk, 0, fmt.Errorf("%w: unsupported hello version %d", ErrLocalRelayHello, v)
	}
	off := len(localRelayMagic) + 1
	copy(pk[:], b[off:off+len(pk)])
	if pk.Null() {
		return pk, 0, fmt.Errorf("%w: null public key", ErrLocalRelayHello)
	}
	port := binary.BigEndian.Uint16(b[off+len(pk):])
	return pk, port, nil
}

// ServeLocalRelay serves attaches on lis until it fails or ctx ends, and closes it. A nil
// allow is only safe with a 0600 unix socket.
func (ce *Client) ServeLocalRelay(ctx context.Context, lis net.Listener, port uint16, allow func(cipher.PubKey) bool) error {
	defer lis.Close() //nolint:errcheck

	// Close on cancel to unblock Accept, else the socket stays bound and the next start fails.
	go func() {
		select {
		case <-ctx.Done():
			_ = lis.Close() //nolint:errcheck
		case <-ce.done:
			_ = lis.Close() //nolint:errcheck
		}
	}()

	for {
		conn, err := lis.Accept()
		if err != nil {
			if ctx.Err() != nil || isClosed(ce.done) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go func(conn net.Conn) {
			// Bound the hello, or a process that never reads pins this goroutine forever.
			_ = conn.SetWriteDeadline(time.Now().Add(localRelayHelloIOTime)) //nolint:errcheck
			if err := writeLocalRelayHello(conn, ce.pk, port); err != nil {
				ce.log.WithError(err).Debug("dmsg local relay: hello write failed")
				_ = conn.Close() //nolint:errcheck
				return
			}
			// Clear it again: the session that follows manages its own
			// deadlines, and a stale write deadline would kill it mid-stream.
			_ = conn.SetWriteDeadline(time.Time{}) //nolint:errcheck
			if err := ce.AcceptLocalRelaySession(ctx, conn, allow); err != nil {
				ce.log.WithError(err).Debug("dmsg local relay session ended with error")
			}
		}(conn)
	}
}

// LocalRelayDialer dials the local acceptor at network/addr. See DialLocalRelay and
// AttachLocalRelay.
type LocalRelayDialer struct {
	Network string
	Addr    string
}

// DialLocalRelay dials, reads the hello, and returns the conn, the acceptor's key and port.
func (d LocalRelayDialer) DialLocalRelay(ctx context.Context, expect *cipher.PubKey) (net.Conn, cipher.PubKey, uint16, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, d.Network, d.Addr)
	if err != nil {
		return nil, cipher.PubKey{}, 0, err
	}
	deadline := time.Now().Add(localRelayHelloIOTime)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetReadDeadline(deadline) //nolint:errcheck
	pk, port, err := readLocalRelayHello(conn)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, cipher.PubKey{}, 0, fmt.Errorf("dmsg: local relay %s://%s: %w", d.Network, d.Addr, err)
	}
	_ = conn.SetReadDeadline(time.Time{}) //nolint:errcheck
	// A mismatch means the socket now fronts another visor, so fail loudly instead of a
	// handshake with the old key.
	if expect != nil && pk != *expect {
		_ = conn.Close() //nolint:errcheck
		return nil, cipher.PubKey{}, 0, fmt.Errorf("dmsg: local relay %s://%s is %s, expected %s", d.Network, d.Addr, pk, *expect)
	}
	return conn, pk, port, nil
}

// PubKey probes the acceptor's key and port, needed before nominating it.
func (d LocalRelayDialer) PubKey(ctx context.Context) (cipher.PubKey, uint16, error) {
	conn, pk, port, err := d.DialLocalRelay(ctx, nil)
	if err != nil {
		return cipher.PubKey{}, 0, err
	}
	_ = conn.Close() //nolint:errcheck
	return pk, port, nil
}

// SessionDialer serves the skynet carrier from the socket, checking the PK in the address
// against the hello so a swapped socket is rejected.
func (d LocalRelayDialer) SessionDialer() SessionDialer {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != CarrierSkynet {
			return nil, fmt.Errorf("dmsg local relay dialer: unsupported carrier %q", network)
		}
		pk, _, err := ParseSkynetAddr(addr)
		if err != nil {
			return nil, err
		}
		conn, _, _, err := d.DialLocalRelay(ctx, &pk)
		return conn, err
	}
}

// AttachLocalRelay nominates the local acceptor as relay and returns its key. The client
// keeps its identity. Use RelayOnly for one session and no entry.
func (ce *Client) AttachLocalRelay(ctx context.Context, network, addr string) (cipher.PubKey, error) {
	d := LocalRelayDialer{Network: network, Addr: addr}
	pk, port, err := d.PubKey(ctx)
	if err != nil {
		return cipher.PubKey{}, err
	}
	if pk == ce.pk {
		// SetRelayPeers drops self-nominations silently, which would leave the
		// caller with a client that never attaches and no reason why.
		return pk, fmt.Errorf("dmsg: local relay %s://%s has this client's own key %s", network, addr, pk)
	}
	ce.SetSessionDialer(d.SessionDialer())
	ce.SetRelayPeers([]cipher.PubKey{pk}, port)
	return pk, nil
}
