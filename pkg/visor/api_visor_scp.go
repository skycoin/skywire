// Package visor pkg/visor/api_visor_scp.go c3-vis-core
// VisorSCP runs dmsgscp transfers inside the visor, which can use dmsg or skynet, unlike the
// standalone CLI.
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
	"github.com/skycoin/skywire/pkg/skynet"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// visorSCPDefaultTimeout bounds the whole transfer when the caller gives none.
const visorSCPDefaultTimeout = 5 * time.Minute

var errVisorSCPCanceled = errors.New("VisorSCP: transfer canceled")

// VisorSCP uploads or downloads over "dmsg" or "skynet". req.LocalPath is on this visor's
// filesystem, not the caller's.
func (v *Visor) VisorSCP(req visorapi.VisorSCPRequest) error {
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
	dialer, err := v.scpDialerFor(req.RemotePK, req.Port, req.Transport, req.Timeout)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transfer := &scpTransfer{cancel: cancel}
	forget, err := v.scpTransfers.add(req.ID, transfer)
	if err != nil {
		return err
	}
	defer forget()
	conn, err := dialer.dial(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return errVisorSCPCanceled
		}
		return err
	}
	return scpTransferRun(ctx, transfer, conn, req, dialer.timeout)
}

// VisorSCPTree copies several files, folders or what a wildcard names. See
// dmsgscp.Tree.
func (v *Visor) VisorSCPTree(req visorapi.VisorSCPTreeRequest) (*visorapi.VisorSCPTreeResult, error) {
	if len(req.Sources) == 0 {
		return nil, errors.New("VisorSCPTree: sources required")
	}
	dialer, err := v.scpDialerFor(req.RemotePK, req.Port, req.Transport, req.Timeout)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tree := &dmsgscp.Tree{Dial: dialer.dial, Remote: req.RemotePK, Idle: dialer.timeout, Recursive: req.Recursive}
	forget, err := v.scpTransfers.add(req.ID, &scpTransfer{cancel: cancel, tree: tree})
	if err != nil {
		return nil, err
	}
	defer forget()
	var res dmsgscp.TreeResult
	switch req.Direction {
	case visorapi.VisorSCPUpload:
		res, err = tree.Upload(ctx, req.Sources, req.Destination)
	case visorapi.VisorSCPDownload:
		res, err = tree.Download(ctx, req.Sources, req.Destination)
	default:
		return nil, fmt.Errorf("VisorSCPTree: bad direction %q", req.Direction)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, errVisorSCPCanceled
		}
		return nil, err
	}
	out := visorapi.VisorSCPTreeResult(res)
	return &out, nil
}

// scpDialer connects to the scp host of one peer.
type scpDialer struct {
	v         *Visor
	pk        cipher.PubKey
	port      uint16
	transport string
	timeout   time.Duration
}

func (v *Visor) scpDialerFor(pk cipher.PubKey, port uint16, transport string, timeout time.Duration) (*scpDialer, error) {
	if pk.Null() {
		return nil, errors.New("VisorSCP: remote_pk required")
	}
	switch transport {
	case "":
		transport = visorapi.VisorSCPTransportDmsg
	case visorapi.VisorSCPTransportDmsg, visorapi.VisorSCPTransportSkynet, visorapi.VisorSCPTransportAuto:
	default:
		return nil, fmt.Errorf("VisorSCP: bad transport %q (want %q, %q or %q)",
			transport, visorapi.VisorSCPTransportDmsg, visorapi.VisorSCPTransportSkynet, visorapi.VisorSCPTransportAuto)
	}
	if port == 0 {
		port = dmsgscp.DefaultPort
	}
	if timeout <= 0 {
		timeout = visorSCPDefaultTimeout
	}
	return &scpDialer{v: v, pk: pk, port: port, transport: transport, timeout: timeout}, nil
}

// dial connects. With auto, later calls stay on the transport of the first.
func (d *scpDialer) dial(ctx context.Context) (conn net.Conn, err error) {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	switch d.transport {
	case visorapi.VisorSCPTransportDmsg:
		conn, err = d.v.dialSCPDmsg(ctx, d.pk, d.port)
	case visorapi.VisorSCPTransportSkynet:
		conn, err = d.v.dialSCPSkynet(ctx, d.pk, d.port)
	default:
		var used string
		conn, used, err = dialSkynetFirst(ctx, "scp", d.pk, d.port, d.v.dialSCPSkynet, d.v.dialSCPDmsg)
		if err == nil {
			d.v.log.WithField("remote", d.pk.String()).Infof("VisorSCP: over %s", used)
			d.transport = visorapi.VisorSCPTransportDmsg
			if used == skynet.TransportSkynet {
				d.transport = visorapi.VisorSCPTransportSkynet
			}
			return conn, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("VisorSCP: dial %s %s:%d: %w", d.transport, d.pk, d.port, err)
	}
	return conn, nil
}

// scpTransfer is one running VisorSCP transfer.
type scpTransfer struct {
	cancel context.CancelFunc
	// client is nil until the peer is connected.
	client atomic.Pointer[dmsgscp.Client]
	// tree is set for VisorSCPTree, and client is not used then.
	tree *dmsgscp.Tree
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

// VisorSCPCancel stops the transfer VisorSCP or VisorSCPTree runs under id. It then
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
	if t.tree != nil {
		out = visorapi.VisorSCPTransferred(t.tree.Progress())
	} else if c := t.client.Load(); c != nil {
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

// dialSCPDmsg dials over the visor's own dmsg client to share its sessions.
func (v *Visor) dialSCPDmsg(ctx context.Context, rPK cipher.PubKey, port uint16) (net.Conn, error) {
	if err := v.mustWaitDmsgReady(); err != nil {
		return nil, err
	}
	return v.dmsgC.DialStream(ctx, dmsg.Addr{PK: rPK, Port: port})
}

// dialSCPSkynet dials the port directly, without the SkyForwardingServerPort handshake,
// since the peer binds it via goServeSkynetMirror.
func (v *Visor) dialSCPSkynet(ctx context.Context, rPK cipher.PubKey, port uint16) (net.Conn, error) {
	if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err != nil {
		return nil, fmt.Errorf("skynet networker not registered: %w", err)
	}
	// First ensure a direct transport, or the skynet dial stalls with no route. Errors are
	// ignored so the dial reports its own.
	_ = v.ensureDirectTransport(ctx, rPK) //nolint:errcheck // best-effort; the dial below handles a genuine miss
	return appnet.DialContext(ctx, appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: rPK,
		Port:   routing.Port(port),
	})
}
