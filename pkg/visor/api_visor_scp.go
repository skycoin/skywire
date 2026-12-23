// Package visor pkg/visor/api_visor_scp.go c3-vis-core
//
// VisorSCP performs a dmsgscp-protocol file transfer from inside
// the visor process. The visor has both transports plumbed
// (dmsg.Client + appnet SkywireNetworker), where a standalone CLI
// has only the dmsg path. Routing the SCP through the visor lets
// callers pick either transport without bolting an appnet shim
// onto the CLI.
//
// Lives in its own file so the dmsgscp / appnet imports stay
// scoped to one compilation unit.
package visor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgscp"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// visorSCPDefaultTimeout bounds the whole transfer (dial + scp
// protocol + payload) when the caller doesn't supply one. Five
// minutes is comfortable for a few-hundred-MB binary over a
// well-routed transport without being so generous that a wedged
// stream sits forever.
const visorSCPDefaultTimeout = 5 * time.Minute

var errVisorSCPCanceled = errors.New("VisorSCP: transfer canceled")

// VisorSCP runs a dmsgscp transfer to req.RemotePK:req.Port over
// req.Transport ("dmsg" or "skynet"), uploading or downloading per
// req.Direction. The local-filesystem path req.LocalPath is read
// or written by THIS visor process — operators running the CLI
// against a different visor see that visor's filesystem, not the
// caller's.
//
// Error categories:
//   - Validation: bad PK / direction / transport / empty paths →
//     wrapped errors with stable prefixes the CLI can surface.
//   - Dial: dmsg session not ready, or skynet networker not yet
//     registered when initRouter raced this call.
//   - Protocol: the dmsgscp.Client surface returns the same
//     fmt.Errorf-wrapped sentinels the standalone client does.
func (v *Visor) VisorSCP(req visorapi.VisorSCPRequest) error {
	if req.RemotePK.Null() {
		return errors.New("VisorSCP: remote_pk required")
	}
	if req.Port == 0 {
		req.Port = dmsgscp.DefaultPort
	}
	if req.LocalPath == "" {
		return errors.New("VisorSCP: local_path required")
	}
	if req.RemotePath == "" {
		return errors.New("VisorSCP: remote_path required")
	}
	switch req.Direction {
	case visorapi.VisorSCPUpload, visorapi.VisorSCPDownload:
	default:
		return fmt.Errorf("VisorSCP: bad direction %q (want %q or %q)",
			req.Direction, visorapi.VisorSCPUpload, visorapi.VisorSCPDownload)
	}
	transport := req.Transport
	if transport == "" {
		transport = visorapi.VisorSCPTransportDmsg
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = visorSCPDefaultTimeout
	}
	transferCtx, transferCancel := context.WithCancel(context.Background())
	defer transferCancel()
	transfer := &scpTransfer{cancel: transferCancel}
	forget, err := v.scpTransfers.add(req.ID, transfer)
	if err != nil {
		return err
	}
	defer forget()
	ctx, cancel := context.WithTimeout(transferCtx, timeout)
	defer cancel()

	var conn net.Conn
	switch transport {
	case visorapi.VisorSCPTransportDmsg:
		conn, err = v.dialSCPDmsg(ctx, req.RemotePK, req.Port)
	case visorapi.VisorSCPTransportSkynet:
		conn, err = v.dialSCPSkynet(ctx, req.RemotePK, req.Port)
	case visorapi.VisorSCPTransportAuto:
		var used string
		conn, used, err = dialSkynetFirst(ctx, "scp", req.RemotePK, req.Port, v.dialSCPSkynet, v.dialSCPDmsg)
		if err == nil {
			v.log.WithField("remote", req.RemotePK.String()).Infof("VisorSCP: %s over %s", req.Direction, used)
		}
	default:
		return fmt.Errorf("VisorSCP: bad transport %q (want %q, %q or %q)",
			transport, visorapi.VisorSCPTransportDmsg, visorapi.VisorSCPTransportSkynet, visorapi.VisorSCPTransportAuto)
	}
	if err != nil {
		if transferCtx.Err() != nil {
			return errVisorSCPCanceled
		}
		return fmt.Errorf("VisorSCP: dial %s %s:%d: %w",
			transport, req.RemotePK, req.Port, err)
	}
	return scpTransferRun(transferCtx, transfer, conn, req, timeout)
}

// scpTransfer is one running VisorSCP transfer.
type scpTransfer struct {
	cancel context.CancelFunc
	// client is nil until the peer is connected.
	client atomic.Pointer[dmsgscp.Client]
}

// scpTransfers holds the running VisorSCP transfers by ID.
type scpTransfers struct {
	mu      sync.Mutex
	running map[string]*scpTransfer
}

// add registers a transfer and returns the func that forgets it.
func (s *scpTransfers) add(id string, t *scpTransfer) (func(), error) {
	if id == "" {
		return func() {}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.running[id]; ok {
		return nil, fmt.Errorf("VisorSCP: transfer %q is already running", id)
	}
	if s.running == nil {
		s.running = map[string]*scpTransfer{}
	}
	s.running[id] = t
	return func() {
		s.mu.Lock()
		delete(s.running, id)
		s.mu.Unlock()
	}, nil
}

// VisorSCPCancel stops the transfer VisorSCP runs under id. VisorSCP then
// returns an error to its own caller, and a partial download is removed.
func (v *Visor) VisorSCPCancel(id string) error {
	v.scpTransfers.mu.Lock()
	t := v.scpTransfers.running[id]
	v.scpTransfers.mu.Unlock()
	if t == nil {
		return fmt.Errorf("VisorSCPCancel: no running transfer %q", id)
	}
	t.cancel()
	return nil
}

// VisorSCPProgress returns how far the transfer VisorSCP runs under id is.
func (v *Visor) VisorSCPProgress(id string) (*visorapi.VisorSCPTransferred, error) {
	v.scpTransfers.mu.Lock()
	t := v.scpTransfers.running[id]
	v.scpTransfers.mu.Unlock()
	if t == nil {
		return nil, fmt.Errorf("VisorSCPProgress: no running transfer %q", id)
	}
	var out visorapi.VisorSCPTransferred
	if c := t.client.Load(); c != nil {
		out.Copied, out.Size = c.Progress()
	}
	return &out, nil
}

// scpTransferRun copies over conn until it is done or ctx ends.
func scpTransferRun(ctx context.Context, t *scpTransfer, conn net.Conn, req visorapi.VisorSCPRequest, idle time.Duration) error {
	client := dmsgscp.NewClient(conn, req.RemotePK)
	client.SetIdleTimeout(idle)
	t.client.Store(client)
	defer client.Close() //nolint:errcheck,gosec
	defer client.CloseOnDone(ctx)()

	var err error
	if req.Direction == visorapi.VisorSCPUpload {
		err = client.Upload(req.LocalPath, req.RemotePath)
	} else {
		err = client.Download(req.RemotePath, req.LocalPath)
	}
	if err != nil && ctx.Err() != nil {
		return errVisorSCPCanceled
	}
	return err
}

// dialSCPDmsg opens a dmsg.Stream to (rPK:port). Reuses the visor's
// existing dmsg.Client (v.dmsgC) so we share sessions with every
// other dmsg consumer instead of paying a fresh handshake.
func (v *Visor) dialSCPDmsg(ctx context.Context, rPK cipher.PubKey, port uint16) (net.Conn, error) {
	if err := v.mustWaitDmsgReady(); err != nil {
		return nil, err
	}
	return v.dmsgC.DialStream(ctx, dmsg.Addr{PK: rPK, Port: port})
}

// dialSCPSkynet opens a route-group stream to (rPK:port) via the
// SkywireNetworker. Goes straight to addr.Port (no
// SkyForwardingServerPort handshake) because the peer's dmsgscp
// host binds its appnet listener directly on its visor port via
// goServeSkynetMirror in init_dmsg.go.
//
// The dial blocks until either the route group is established or
// the caller's deadline fires. Errors propagate verbatim from the
// router — the wrapping VisorSCP call layers in "skynet PK:port"
// context for the CLI to surface.
func (v *Visor) dialSCPSkynet(ctx context.Context, rPK cipher.PubKey, port uint16) (net.Conn, error) {
	if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err != nil {
		return nil, fmt.Errorf("skynet networker not registered: %w", err)
	}
	// Best-effort: ensure a direct (LAN, stcpr or sudph) transport to the peer
	// exists so skynet has a real route to dial over instead of
	// blocking to the caller's deadline. This mirrors the pty skynet
	// dialer (skywireDialer.DialStream), which is what makes `cli pty
	// exec --scheme skynet` stable; without it the appnet dial below
	// has no route and stalls. The error is intentionally swallowed —
	// exactly as the pty path does — so the dial still runs and
	// surfaces its own "no route" error if the peer is genuinely
	// unreachable (or is a non-visor host that can't peer a transport).
	_ = v.ensureDirectTransport(ctx, rPK) //nolint:errcheck // best-effort; the dial below handles a genuine miss
	return appnet.DialContext(ctx, appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: rPK,
		Port:   routing.Port(port),
	})
}
