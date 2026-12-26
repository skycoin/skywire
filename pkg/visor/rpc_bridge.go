// Package visor pkg/visor/rpc_bridge.go c3-vis-core
// TCP bridge for CLI --via on the CLI RPC port. Header is magic(6), scheme(1: dmsg, skynet,
// hypervisor, port route), PK(33), port (2, LE). The visor's identity is used.
package visor

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/soheilhy/cmux"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// bridgeMagic is the cmux prefix, chosen not to collide with gob or the HTTP/2 preface.
const bridgeMagic = "SKYBRI"

const (
	bridgeSchemeDmsg   byte = 0
	bridgeSchemeSkynet byte = 1
	// bridgeSchemeHypervisor reaches a visor attached to this hypervisor
	// through the RPC conn the hypervisor already holds to it.
	bridgeSchemeHypervisor byte = 2
	// bridgeSchemePortSkynet reaches the target port over a skynet route,
	// the dialer `pty exec --transport skynet` uses. No dmsg fallback.
	bridgeSchemePortSkynet byte = 3

	// bridgeHeaderSize = 6 magic + 1 scheme + 33 PK + 2 port = 42.
	bridgeHeaderSize = 42

	// bridgeHeaderTimeout caps the wait for the header, which a real CLI sends at once.
	bridgeHeaderTimeout = 5 * time.Second

	// bridgeDialTimeout caps opening the stream to the peer. Longer means it is offline.
	bridgeDialTimeout = 20 * time.Second
)

// serveRPCBridge accepts bridge conns and opens a stream by the header's scheme byte.
func serveRPCBridge(ctx context.Context, log *logging.Logger, lis net.Listener, v *Visor) {
	for {
		conn, err := lis.Accept()
		if err != nil {
			if isShutdownAcceptErr(err) || ctx.Err() != nil {
				return
			}
			log.WithError(err).Debug("rpc bridge accept error")
			continue
		}
		go handleBridgeConn(ctx, log, conn, v)
	}
}

// isShutdownAcceptErr reports normal shutdown accept errors, to avoid log floods. The string
// match covers wrapping that would break errors.Is.
func isShutdownAcceptErr(err error) bool {
	if errors.Is(err, net.ErrClosed) ||
		errors.Is(err, cmux.ErrListenerClosed) ||
		errors.Is(err, cmux.ErrServerClosed) {
		return true
	}
	s := err.Error()
	return s == "mux: listener closed" || s == "mux: server closed"
}

func handleBridgeConn(ctx context.Context, log *logging.Logger, tcpConn net.Conn, v *Visor) {
	defer tcpConn.Close() //nolint:errcheck,gosec

	if err := tcpConn.SetReadDeadline(time.Now().Add(bridgeHeaderTimeout)); err != nil {
		log.WithError(err).Debug("rpc bridge: set header deadline")
		return
	}
	header := make([]byte, bridgeHeaderSize)
	if _, err := io.ReadFull(tcpConn, header); err != nil {
		log.WithError(err).Debug("rpc bridge: read header")
		return
	}
	if err := tcpConn.SetReadDeadline(time.Time{}); err != nil {
		log.WithError(err).Debug("rpc bridge: clear header deadline")
		return
	}

	if string(header[:6]) != bridgeMagic {
		log.WithField("got", string(header[:6])).Warn("rpc bridge: magic prefix mismatch")
		return
	}
	scheme := header[6]
	var targetPK cipher.PubKey
	copy(targetPK[:], header[7:40])
	targetPort := binary.LittleEndian.Uint16(header[40:42])

	var stream io.ReadWriteCloser
	var err error
	var path string
	switch scheme {
	case bridgeSchemeDmsg:
		// Prefer skynet through a direct transport or relay, with dmsg servers as fallback.
		if !v.isDmsgServiceKey(targetPK) {
			if conn, serr := v.dialDmsgOverSkynetBounded(ctx, targetPK, targetPort); serr == nil {
				stream, path = conn, "dmsg over "+bridgeSkynetPath(conn)
				break
			}
		}
		stream, err = openDmsgStream(ctx, v.dmsgC, targetPK, targetPort)
		path = "dmsg"
	case bridgeSchemeSkynet:
		stream, err = openSkynetStream(v, targetPK)
		path = "skynet"
	case bridgeSchemeHypervisor:
		stream, err = v.rpcTunnelDial(targetPK)
		path = "hypervisor rpc"
	case bridgeSchemePortSkynet:
		var conn net.Conn
		conn, err = v.dialPortSkynet(ctx, targetPK, targetPort)
		if err == nil {
			stream, path = conn, bridgeSkynetPath(conn)
		}
	default:
		log.WithField("scheme", scheme).Warn("rpc bridge: unsupported scheme")
		return
	}
	if err != nil {
		log.WithError(err).
			WithField("scheme", scheme).
			WithField("target_pk", targetPK.String()).
			Debug("rpc bridge: open stream failed")
		return
	}
	defer stream.Close() //nolint:errcheck,gosec

	established := log.WithField("scheme", scheme).
		WithField("target_pk", targetPK.String()).
		WithField("port", targetPort).
		WithField("path", path)
	if targetPort == skyenv.DmsgPtyPort {
		// pty exec, shell and fs mount: the operator wants to see the path.
		established.Info("rpc bridge: stream established")
	} else {
		established.Debug("rpc bridge: stream established")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(stream, tcpConn) //nolint:errcheck,gosec
		_ = stream.Close()              //nolint:errcheck,gosec
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(tcpConn, stream) //nolint:errcheck,gosec
		_ = tcpConn.Close()             //nolint:errcheck,gosec
	}()
	wg.Wait()
}

// openDmsgStream opens a dmsg stream from the visor's own dmsg
// client to (targetPK, targetPort).
func openDmsgStream(ctx context.Context, dmsgC *dmsg.Client, targetPK cipher.PubKey, targetPort uint16) (io.ReadWriteCloser, error) {
	if dmsgC == nil {
		return nil, errors.New("dmsg client not available")
	}
	dialCtx, cancel := context.WithTimeout(ctx, bridgeDialTimeout)
	defer cancel()
	stream, err := dmsgC.Dial(dialCtx, dmsg.Addr{PK: targetPK, Port: targetPort})
	if err != nil {
		return nil, err
	}
	return stream, nil
}

// dialPortSkynet opens a skynet route to the target port. ctx bounds the conn's life, and
// the dial alone is capped at bridgeDialTimeout.
func (v *Visor) dialPortSkynet(ctx context.Context, targetPK cipher.PubKey, targetPort uint16) (net.Conn, error) {
	// A saved pty fs mount starts dialing before the transport module is up.
	if v.tpM == nil || v.router == nil {
		return nil, errors.New("skynet not available yet")
	}
	// The conn keeps dialConnWithin's ctx, which has no deadline to split, so
	// the direct transport attempt gets its share of the wait here.
	start := time.Now()
	tpCtx, cancel := context.WithTimeout(ctx, bridgeDialTimeout/directAttemptShare)
	tpErr := v.ensureDirectTransport(tpCtx, targetPK)
	cancel()
	conn, err := dialConnWithin(ctx, bridgeDialTimeout-time.Since(start), func(dialCtx context.Context) (net.Conn, error) {
		return skywireDialer{}.DialStream(dialCtx, targetPK, targetPort)
	})
	if err != nil && tpErr != nil {
		return nil, fmt.Errorf("no direct transport: %v; skynet: %w", tpErr, err)
	}
	return conn, err
}

// dialConnWithin runs dial on a ctx that wait cancels, and that the returned conn
// keeps until it closes. A dial cut off by wait says so, not "context canceled".
func dialConnWithin(ctx context.Context, wait time.Duration, dial func(context.Context) (net.Conn, error)) (net.Conn, error) {
	dialCtx, cancel := context.WithCancelCause(ctx)
	timeout := fmt.Errorf("dial timed out after %s", wait)
	timer := time.AfterFunc(wait, func() { cancel(timeout) })
	conn, err := dial(dialCtx)
	if err != nil || !timer.Stop() {
		cancel(nil)
		if err == nil {
			_ = conn.Close() //nolint:errcheck,gosec
			return nil, timeout
		}
		if errors.Is(context.Cause(dialCtx), timeout) {
			return nil, fmt.Errorf("%w: %w", timeout, err)
		}
		return nil, err
	}
	return &connCancel{Conn: conn, cancel: func() { cancel(nil) }}, nil
}

// connCancel releases its dial context when the conn closes.
type connCancel struct {
	net.Conn
	cancel context.CancelFunc
}

func (c *connCancel) Close() error {
	c.cancel()
	return c.Conn.Close()
}

// openSkynetStream opens a VStream to targetPK on route ID 0 (VisorRPCPacket), creating a
// stcpr or sudph transport if needed.
func openSkynetStream(v *Visor, targetPK cipher.PubKey) (io.ReadWriteCloser, error) {
	if v.transportRPCMux == nil {
		return nil, errors.New("transport-RPC mux not initialized (no hypervisors or dmsgpty whitelist configured)")
	}
	if err := v.ensureFastTransport(targetPK); err != nil {
		return nil, err
	}
	stream, err := v.transportRPCMux.Dial(targetPK, "")
	if err != nil {
		return nil, err
	}
	return stream, nil
}
