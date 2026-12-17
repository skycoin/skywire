// Package visor pkg/visor/rpc_bridge.go c3-vis-core
//
// TCP→{dmsg,skynet} bridge for the CLI's `--via <scheme>://<pk>`
// flow. Multiplexed onto the visor's existing CLI RPC port
// (v.conf.CLIAddr, default localhost:3435) via cmux: any conn
// starting with the 6-byte magic bridgeMagic is routed here,
// everything else falls through to gRPC or net/rpc.
//
// Header (sent by the CLI after cmux matched the magic prefix):
//
//	6 bytes — magic ("SKYBRI"). cmux peeks this but doesn't
//	          consume it, so we read all 42 bytes ourselves.
//	1 byte  — scheme: 0 = dmsg, 1 = skynet, 2 = hypervisor (rpc_tunnel.go),
//	          3 = skynet route to the port (pty fs mount)
//	33 bytes — target visor PK
//	2 bytes — little-endian uint16. Dmsg port for scheme=0
//	          (typically DmsgVisorRPCPort = 57). Ignored for
//	          scheme=1.
//
// Total: 42 bytes.
//
// After header is read, the visor opens the appropriate stream
// using ITS OWN identity (dmsg client for scheme=0, transport-RPC
// mux for scheme=1), then bidirectionally io.Copy's between the
// TCP conn and the stream. CLI's rpc.Client runs on the TCP conn;
// remote's rpc.Server runs on the other side of the stream; both
// speak gob, no protocol translation. CLI inherits the visor's
// whitelist eligibility on the remote without needing its own
// keypair.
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

// bridgeMagic is the 6-byte cmux-matched prefix. Chosen so it
// can't collide with gob's first bytes (used by net/rpc) or the
// HTTP/2 preface (used by gRPC).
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

	// bridgeHeaderTimeout caps how long the visor waits for the
	// CLI to send the header. A real CLI sends it immediately
	// after connecting; a stalled connection without the header
	// is a misbehaving caller and should be closed quickly.
	bridgeHeaderTimeout = 5 * time.Second

	// bridgeDialTimeout caps the time spent opening the dmsg or
	// skynet stream to the target peer. dmsg-discovery / transport
	// auto-create usually finish well under this; a longer wait
	// means the target is offline.
	bridgeDialTimeout = 20 * time.Second
)

// serveRPCBridge accepts conns on lis (which was cmux-matched by
// the bridgeMagic prefix) and dispatches each to the dmsg or
// skynet stream opener based on the header's scheme byte.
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

// isShutdownAcceptErr returns true for the family of accept-loop
// errors that indicate normal shutdown rather than a real fault.
// Without matching all of these, visor shutdown produces dozens of
// DEBUG-level "rpc bridge accept error" log lines (cmux returns one
// per pending accept when its parent listener closes) that drown the
// genuine shutdown trace.
//
// Two layers of matching:
//   - errors.Is against the exported sentinels (cmux exports both
//     ErrListenerClosed and ErrServerClosed; net.ErrClosed is the
//     stdlib equivalent for the underlying listener).
//   - String suffix fallback for cmux's internal-wrap paths — its
//     errListenerClosed is a string-typed value but a future
//     refactor that wraps it via fmt.Errorf("...: %w", err) would
//     break errors.Is. The string match keeps the quieting robust.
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
		// A peer the visor has a skynet transport to (or a relay that does)
		// is reached over it, as DmsgHTTP does: the pty host, sftp and scp
		// listen on skynet at the same port. dmsg servers are the fallback.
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

// dialPortSkynet opens a skynet route to targetPK:targetPort with the pty
// skynet dialer. ctx bounds the conn's life; the dial alone is capped at
// bridgeDialTimeout.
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

// openSkynetStream opens a VStream via the visor's transport-RPC
// mux to targetPK on route ID 0 (VisorRPCPacket). Auto-creates a
// stcpr or sudph transport if one doesn't already exist (same
// stcpr→sudph fallback as autoUpgradeHypervisorTransport).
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
