// Package pty pkg/pty/host.go c3-vis-pty
package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

// Host is the main pty instance. dmsgC serves listening and logging, and outbound proxy
// dials go through dialer.
type Host struct {
	dmsgC  *dmsg.Client
	dialer StreamDialer
	wl     Whitelist

	peerSessions *PeerSessions

	cliN  atomic.Int32
	connN atomic.Int32

	// sessions tracks detach/reattach sessions. It is always allocated but used only when
	// persistSessions is set.
	sessions   *sessionRegistry
	persistMu  sync.Mutex
	persist    bool
	sessionTTL time.Duration

	// execPool caches Exec sessions by remote PK, port and dialer to skip the 10-15s setup. A
	// failed Exec retires its session.
	execMu   sync.Mutex
	execPool map[execKey]*pooledExec

	// keyAccess holds the per-key limits, see key_access.go.
	keyAccessMu sync.RWMutex
	keyAccess   map[cipher.PubKey]KeyAccess
	// sftpChildArgv serves files as a key's user, see sftp_child.go.
	sftpChildArgv []string
	// rsyncChildArgv serves rsync, see rsync_subsystem.go.
	rsyncChildArgv []string
}

// NewHost creates a Host that dials outbound over dmsg. Use NewHostWithDialer for another
// transport.
func NewHost(dmsgC *dmsg.Client, wl Whitelist) *Host {
	return NewHostWithDialer(dmsgC, wl, dmsgDialer{c: dmsgC})
}

// NewHostWithDialer creates a Host with its own outbound dialer. dmsgC is still needed for
// listening and logging.
func NewHostWithDialer(dmsgC *dmsg.Client, wl Whitelist, dialer StreamDialer) *Host {
	host := new(Host)
	host.dmsgC = dmsgC
	host.dialer = dialer
	host.wl = wl
	host.sessions = newSessionRegistry()
	return host
}

// SetPersistentSessions keeps shells alive across dropped streams. ttl <= 0 means
// defaultSessionTTL. Off by default, and the caller must also run RunSessionGC.
func (h *Host) SetPersistentSessions(enable bool, ttl time.Duration) {
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}
	h.persistMu.Lock()
	h.persist = enable
	h.sessionTTL = ttl
	h.persistMu.Unlock()
}

// persistentSessions reports whether persistence is enabled, with its TTL.
func (h *Host) persistentSessions() (bool, time.Duration) {
	h.persistMu.Lock()
	defer h.persistMu.Unlock()
	return h.persist, h.sessionTTL
}

// RunSessionGC reaps detached or exited sessions until ctx is done. It returns at once if
// persistence is off.
func (h *Host) RunSessionGC(ctx context.Context) {
	enabled, ttl := h.persistentSessions()
	if !enabled {
		return
	}
	t := time.NewTicker(defaultSessionGCTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if n := h.sessions.reap(now, ttl); n > 0 {
				h.log().Debugf("pty session GC reaped %d idle/exited session(s)", n)
			}
		}
	}
}

// ExecRemote runs a one-shot command on a remote host with this Host's dmsg client, skipping
// the local CLI socket. The remote whitelist still gates it.
func (h *Host) ExecRemote(ctx context.Context, rPK cipher.PubKey, rPort uint16, req *CommandExecReq) (*CommandExecResult, error) {
	return h.ExecRemoteVia(ctx, h.dialer, rPK, rPort, req)
}

// ExecRemoteVia is ExecRemote over the given dialer, to pin the transport to dmsg or skynet.
func (h *Host) ExecRemoteVia(ctx context.Context, dialer StreamDialer, rPK cipher.PubKey, rPort uint16, req *CommandExecReq) (*CommandExecResult, error) {
	if rPort == 0 {
		rPort = DefaultPort
	}
	key := execKey{pk: rPK, port: rPort, dialer: fmt.Sprintf("%T", dialer)}

	// Reuse a pooled session. A failed one is retired and the error returned, with no auto
	// retry, since the command may already have run.
	if pe := h.acquireExec(key); pe != nil {
		resp, err := execWithin(pe.sess, req)
		h.releaseExec(key, pe, err)
		return resp, err
	}

	// Cold path: no pooled session — dial + handshake, run, then pool the
	// live session instead of tearing it down.
	stream, err := dialer.DialStream(ctx, rPK, rPort)
	if err != nil {
		return nil, fmt.Errorf("dmsgpty: dial %s:%d: %w", rPK, rPort, err)
	}
	ptyC, err := NewPtyClient(stream)
	if err != nil {
		_ = stream.Close() //nolint:errcheck
		return nil, fmt.Errorf("dmsgpty: new pty client: %w", err)
	}
	resp, err := execWithin(ptyC, req)
	if err != nil {
		_ = ptyC.Close() //nolint:errcheck // closes the underlying stream too
		return nil, err
	}
	h.cacheExec(key, ptyC)
	return resp, nil
}

// ServeCLI listens for CLI connections via the provided listener.
func (h *Host) ServeCLI(ctx context.Context, lis net.Listener) error {

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		<-ctx.Done()
		_ = lis.Close() //nolint:errcheck
	}()

	log := logging.MustGetLogger("dmsg_pty:cli-server")
	if h.dmsgC != nil {
		if masterLogger := h.dmsgC.MasterLogger(); masterLogger != nil {
			log = masterLogger.PackageLogger("dmsg_pty:cli-server")
		}
	}

	mux := cliEndpoints(h)

	var backoff netutil.AcceptBackoff
	for {
		conn, err := lis.Accept()
		if err != nil {
			if err == io.ErrClosedPipe || errors.Is(err, net.ErrClosed) {
				log.Debug("Cleanly stopped serving.")
				return nil
			}
			if backoff.Retry(err) {
				log.WithError(err).Warn("Failed to accept CLI connection with temporary error, continuing...")
				continue
			}
			log.WithError(err).Error("Failed to accept CLI connection with permanent error.")
			return err
		}
		backoff.Reset()

		log := log.WithField("cli_id", h.cliN.Add(1))
		log.Debug("CLI connection accepted.")
		go func() {
			h.serveConn(ctx, log, &mux, conn)
			h.cliN.Add(-1)
		}()
	}
}

// ListenAndServe serves the host over the dmsg network via the given dmsg port.
func (h *Host) ListenAndServe(ctx context.Context, port uint16) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	mux := dmsgEndpoints(h)

	lis, err := h.dmsgC.Listen(port)
	if err != nil {
		return err
	}

	log := logging.MustGetLogger("dmsg_pty")
	masterLogger := h.dmsgC.MasterLogger()
	if masterLogger != nil {
		log = masterLogger.PackageLogger("dmsg_pty")
	}

	go func() {
		<-ctx.Done()
		log.
			WithError(lis.Close()).
			Debug("Serve() ended.")
	}()

	var backoff netutil.AcceptBackoff
	for {
		stream, err := lis.AcceptStream()
		if err != nil {
			log := log.WithError(err)
			if err == io.ErrClosedPipe || err == dmsg.ErrEntityClosed ||
				errors.Is(err, net.ErrClosed) {
				log.Debug("Cleanly stopped serving.")
				return nil
			}
			if backoff.Retry(err) {
				log.Warn("Failed to accept dmsg.Stream with temporary error, continuing...")
				continue
			}
			log.Error("Failed to accept dmsg.Stream with permanent error.")
			return err
		}
		backoff.Reset()

		rPK := stream.RawRemoteAddr().PK
		log := log.WithField("remote_pk", rPK.String())
		log.Debug("Processing dmsg.Stream...")

		if !h.authorize(log, rPK) {
			err := writeResponse(stream,
				errors.New("dmsg stream rejected by whitelist"))
			log.WithError(err).Warn()

			if err := stream.Close(); err != nil {
				log.WithError(err).Warn("Stream closed with error.")
			}
			continue
		}

		log = log.WithField("conn_id", h.connN.Add(1))
		log.Debug("dmsg.Stream accepted.")
		log = stream.Logger().WithField("dmsgpty", "stream")
		connCtx := withRemotePK(ctx, rPK)
		go func() {
			h.serveConn(connCtx, log, &mux, stream)
			h.connN.Add(-1)
		}()
	}
}

// PKExtractor gets the remote PK from an accepted conn for whitelist checks on non-dmsg
// listeners. Returning false rejects the conn before any handshake.
type PKExtractor func(conn net.Conn) (cipher.PubKey, bool)

// ListenAndServeNet serves dmsgpty on any net.Listener, such as a skynet one. A nil
// extractPK rejects conns, since skipping the whitelist would weaken the trust model.
func (h *Host) ListenAndServeNet(ctx context.Context, lis net.Listener, extractPK PKExtractor) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	mux := dmsgEndpoints(h)

	log := logging.MustGetLogger("dmsg_pty_net")
	if h.dmsgC != nil {
		if ml := h.dmsgC.MasterLogger(); ml != nil {
			log = ml.PackageLogger("dmsg_pty_net")
		}
	}

	go func() {
		<-ctx.Done()
		log.WithError(lis.Close()).Debug("ListenAndServeNet() ended.")
	}()

	var backoff netutil.AcceptBackoff
	for {
		conn, err := lis.Accept()
		if err != nil {
			log := log.WithError(err)
			if err == io.ErrClosedPipe || errors.Is(err, net.ErrClosed) {
				log.Debug("Cleanly stopped serving.")
				return nil
			}
			if backoff.Retry(err) {
				log.Warn("Failed to accept net.Conn with temporary error, continuing...")
				continue
			}
			log.Error("Failed to accept net.Conn with permanent error.")
			return err
		}
		backoff.Reset()

		var rPK cipher.PubKey
		var ok bool
		if extractPK != nil {
			rPK, ok = extractPK(conn)
		}
		if !ok {
			log.Warn("Accepted conn rejected: PK extraction failed (nil extractor or non-skywire conn).")
			_ = conn.Close() //nolint:errcheck,gosec
			continue
		}

		logC := log.WithField("remote_pk", rPK.String())
		if !h.authorize(logC, rPK) {
			err := writeResponse(conn, errors.New("net stream rejected by whitelist"))
			logC.WithError(err).Warn()
			if err := conn.Close(); err != nil {
				logC.WithError(err).Warn("Conn closed with error.")
			}
			continue
		}

		logC = logC.WithField("conn_id", h.connN.Add(1))
		logC.Debug("net.Conn accepted.")
		connCtx := withRemotePK(ctx, rPK)
		go func() {
			h.serveConn(connCtx, logC, &mux, conn)
			h.connN.Add(-1)
		}()
	}
}

// serveConn serves a CLI connection or dmsg stream.
func (h *Host) serveConn(ctx context.Context, log logging.FieldLogger, mux *hostMux, conn net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if pk := remotePKFromCtx(ctx); !pk.Null() && h.peerSessions != nil {
		defer h.peerSessions.Add(pk, cancel)()
		// Checked again, in case the key was removed since the accept.
		if !h.authorize(log, pk) {
			cancel()
		}
	}

	closeErr := make(chan error, 1)
	go func() {
		<-ctx.Done()
		closeErr <- conn.Close()
		close(closeErr)
	}()

	log.WithError(mux.ServeConn(ctx, conn)).
		WithField("error_close", <-closeErr).
		WithField("remote_addr", conn.RemoteAddr()).
		Debug("Stopped serving connection.")
}

// authorize returns true if the provided public key is whitelisted.
func (h *Host) authorize(log logging.FieldLogger, rPK cipher.PubKey) bool {
	ok, err := h.wl.Get(rPK)
	if err != nil {
		log.WithError(err).Error("pty.Whitelist error.")
		return false
	}
	if !ok {
		log.Warn("Public key rejected by whitelist.")
		return false
	}
	return true
}

// log returns the logger for all output. It must handle a nil dmsgC, as the direct TCP host
// is built as NewHost(nil, wl).
func (h *Host) log() logging.FieldLogger {
	if h == nil || h.dmsgC == nil {
		return logging.MustGetLogger("dmsgpty_host")
	}
	return h.dmsgC.Logger().WithField("dmsgpty", "host")
}

// <<< ENDPOINTS >>>

// cliEndpoints returns the endpoints served for CLI connections.
func cliEndpoints(h *Host) (mux hostMux) {
	mux.Handle(WhitelistURI, handleWhitelist(h)) //nolint:errcheck,gosec
	mux.Handle(PtyURI, handlePty(h))             //nolint:errcheck,gosec
	mux.Handle(PtyProxyURI, handleProxy(h))      //nolint:errcheck,gosec
	return mux
}

// dmsgEndpoints returns the endpoints served for remote dmsg connections.
func dmsgEndpoints(h *Host) (mux hostMux) {
	mux.Handle(PtyURI, handlePty(h))                                    //nolint:errcheck,gosec
	mux.HandleConn(SftpURI, handleSftp(h))                              //nolint:errcheck,gosec
	mux.HandleConn(ExecStreamURI, handleExecStream(h))                  //nolint:errcheck,gosec
	mux.HandleConn(RsyncURI, handleRsync(h))                            //nolint:errcheck,gosec
	mux.HandleConn(RsyncURI+uriUserInfix+"*", handleRsync(h))           //nolint:errcheck,gosec
	mux.Handle(PtyURI+uriUserInfix+"*", handlePty(h))                   //nolint:errcheck,gosec
	mux.HandleConn(SftpURI+uriUserInfix+"*", handleSftp(h))             //nolint:errcheck,gosec
	mux.HandleConn(ExecStreamURI+uriUserInfix+"*", handleExecStream(h)) //nolint:errcheck,gosec
	mux.connAdmit = h.keyAccessAdmit
	return mux
}

//go:generate go run ../../internal/rpcgen -type WhitelistGateway=registerWhitelistGateway,LocalPtyGateway=registerLocalPtyGateway,ProxiedPtyGateway=registerProxiedPtyGateway,sessionPtyGateway=registerSessionPtyGateway -o rpc_register.go

func handleWhitelist(h *Host) handleFunc {
	//	return func(ctx context.Context, uri *url.URL, rpcS *rpc.Server) error {
	return func(_ context.Context, _ *url.URL, rpcS *rpc.Server) error {
		return registerWhitelistGateway(rpcS, WhitelistRPCName, NewWhitelistGateway(h.wl))
	}
}

func handlePty(h *Host) handleFunc {
	//	return func(ctx context.Context, uri *url.URL, rpcS *rpc.Server) error {
	return func(ctx context.Context, uri *url.URL, rpcS *rpc.Server) error {
		if refusal := h.keyAccessShellRefusal(remotePKFromCtx(ctx)); refusal != nil {
			return refusal
		}
		user, err := h.keyRunAs(remotePKFromCtx(ctx), subsystemURIUser(uri))
		if err != nil {
			return err
		}
		// With persistence, a dropped connection detaches rather than stops the shell, and the GC
		// reaps it if nothing reattaches within the TTL.
		if enabled, _ := h.persistentSessions(); enabled {
			gw := newSessionPtyGateway(h, remotePKFromCtx(ctx))
			gw.runAs = user
			go func() {
				<-ctx.Done()
				gw.detach()
				h.log().Debug("PTY stream detached (session kept alive).")
			}()
			return registerSessionPtyGateway(rpcS, PtyRPCName, gw)
		}
		// Classic path: one pty per connection, killed when the stream ends.
		pty := NewPty()
		pty.runAsSet(user)
		go func() {
			<-ctx.Done()
			h.log().
				WithError(pty.Stop()).
				Debug("PTY stopped.")
		}()
		return registerLocalPtyGateway(rpcS, PtyRPCName, &LocalPtyGateway{ses: pty, runAs: user})
	}
}

// ServeProxyConn serves a CLI conn that may only proxy to a remote host, as any local user
// can reach the RPC port. ownPK is a local shell, so it needs ownPKAllowed.
func (h *Host) ServeProxyConn(ctx context.Context, conn net.Conn, ownPK cipher.PubKey, ownPKAllowed bool) {
	var mux hostMux
	mux.Handle(PtyProxyURI, handleProxyChecked(h, func(pk cipher.PubKey) error { //nolint:errcheck,gosec
		if pk == ownPK && !ownPKAllowed {
			return fmt.Errorf("pty to this visor's own key over the visor RPC is disabled (set pty.allow_rpc_exec=true, or use --standalone)")
		}
		return nil
	}))
	h.serveConn(ctx, h.log(), &mux, conn)
}

func handleProxy(h *Host) handleFunc {
	return handleProxyChecked(h, func(cipher.PubKey) error { return nil })
}

// handleProxyChecked is handleProxy with targetCheck run on the requested
// key before anything is dialed.
func handleProxyChecked(h *Host, targetCheck func(cipher.PubKey) error) handleFunc {
	return func(ctx context.Context, uri *url.URL, rpcS *rpc.Server) error {
		q := uri.Query()

		// Get query values.
		var pk cipher.PubKey
		if err := pk.Set(q.Get("pk")); err != nil {
			return fmt.Errorf("invalid query value 'pk': %w", err)
		}
		if err := targetCheck(pk); err != nil {
			return err
		}
		var port uint16
		if _, err := fmt.Sscan(q.Get("port"), &port); err != nil {
			return fmt.Errorf("invalid query value 'port': %w", err)
		}

		// Proxy request.
		stream, err := h.dialer.DialStream(ctx, pk, port)
		if err != nil {
			return err
		}
		go func() {
			<-ctx.Done()
			h.log().
				WithError(stream.Close()).
				Debug("Closed proxy dmsg stream.")
		}()

		ptyC, err := NewPtyClient(stream)
		if err != nil {
			return err
		}
		go func() {
			<-ctx.Done()
			h.log().
				WithError(ptyC.Close()).
				Debug("Closed proxy pty client.")
		}()
		return registerProxiedPtyGateway(rpcS, PtyRPCName, &ProxiedPtyGateway{ptyC: ptyC})
	}
}
