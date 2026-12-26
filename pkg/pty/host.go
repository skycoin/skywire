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

// Host represents the main instance of pty.
//
// dmsgC is kept for the listening side (ListenAndServe) and logger
// access; the outbound proxy-dial side now goes through `dialer` so
// callers can plug in a transport-aware StreamDialer. NewHost wires
// the default dmsg adapter so behavior is unchanged when callers
// don't opt in.
type Host struct {
	dmsgC  *dmsg.Client
	dialer StreamDialer
	wl     Whitelist

	peerSessions *PeerSessions

	cliN  atomic.Int32
	connN atomic.Int32

	// sessions tracks persistent detach/reattach pty sessions. Always
	// allocated; only used when persistSessions is set. See
	// pty_session_registry.go.
	sessions   *sessionRegistry
	persistMu  sync.Mutex
	persist    bool
	sessionTTL time.Duration

	// execPool caches established one-shot Exec sessions keyed by
	// (remote PK, port, dialer) so repeated `cli pty exec` to the same
	// peer skip the dial + handshake (the ~10-15s/exec cost). See
	// exec_pool.go — the remote Exec gateway is stateless, so reuse is
	// safe, and a failed Exec retires the session so a dead conn never
	// wedges.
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

// NewHost creates a new pty.Host with a given dmsg.Client and
// whitelist. Outbound proxy dials go over dmsg via the default
// adapter (pre-refactor behavior). Callers that want the outbound
// side to use a different transport — typically the visor with its
// transport.Manager — should use NewHostWithDialer instead.
func NewHost(dmsgC *dmsg.Client, wl Whitelist) *Host {
	return NewHostWithDialer(dmsgC, wl, dmsgDialer{c: dmsgC})
}

// NewHostWithDialer constructs a Host with an explicit outbound
// StreamDialer. dmsgC is still required for the listening side
// (ListenAndServe binds the dmsg port for incoming proxy requests)
// and for logger plumbing — only the OUTBOUND proxy dial flows
// through the supplied dialer.
//
// Pass dmsgDialer{c: dmsgC} to keep dmsg-only outbound (equivalent
// to NewHost). Pass a transport-aware adapter (Phase 2) to let
// `cli dmsg pty start` ride the visor's existing transports.
func NewHostWithDialer(dmsgC *dmsg.Client, wl Whitelist, dialer StreamDialer) *Host {
	host := new(Host)
	host.dmsgC = dmsgC
	host.dialer = dialer
	host.wl = wl
	host.sessions = newSessionRegistry()
	return host
}

// SetPersistentSessions enables (or disables) host-side pty session
// persistence: when on, an interactive pty's shell survives a dropped stream
// (the host detaches the follower instead of killing the shell) and lingers in
// the registry until reattached or GC'd. ttl bounds how long a detached,
// follower-less session lives before the GC reaps it; ttl <= 0 uses
// defaultSessionTTL. Off by default — the caller (the visor, from config) opts
// in, then runs RunSessionGC to start the sweeper.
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

// RunSessionGC periodically reaps detached/exited persistent sessions until ctx
// is done. No-op (returns immediately) when persistence isn't enabled. The
// visor runs this in a goroutine for the lifetime of the pty listeners.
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

// ExecRemote runs a one-shot command on the remote dmsgpty host at
// (rPK, rPort) using this host's dmsg client. Equivalent to what a CLI
// client would obtain via the proxy path, but skips the local CLI
// socket entirely — callers that already hold a Host (notably the
// visor's own RPC layer) can drive Exec without the intermediate
// unix-socket-or-tcp control listener. Same trust model: the remote's
// whitelist gates the connection on its own PK admission.
func (h *Host) ExecRemote(ctx context.Context, rPK cipher.PubKey, rPort uint16, req *CommandExecReq) (*CommandExecResult, error) {
	return h.ExecRemoteVia(ctx, h.dialer, rPK, rPort, req)
}

// ExecRemoteVia runs ExecRemote against the supplied dialer instead
// of the Host's configured one. Used when the caller wants to pin
// the transport (e.g. dmsg-only / skynet-only) rather than ride the
// Host's MultiDialer chain. Pass pty.NewDmsgDialer(c) to force
// dmsg, or the visor's skywireDialer to force skynet.
//
// Same protocol, same wire shape — the dialer only changes the
// underlying transport that carries the dmsgpty stream.
func (h *Host) ExecRemoteVia(ctx context.Context, dialer StreamDialer, rPK cipher.PubKey, rPort uint16, req *CommandExecReq) (*CommandExecResult, error) {
	if rPort == 0 {
		rPort = DefaultPort
	}
	key := execKey{pk: rPK, port: rPort, dialer: fmt.Sprintf("%T", dialer)}

	// Fast path: reuse a pooled session, skipping the dial + handshake (the
	// dominant ~10-15s/exec). Safe because the remote Exec gateway is
	// stateless (exec_gateway.go). On an RPC/connection error — NOT a
	// non-zero command exit, which returns err==nil with the code in resp —
	// releaseExec retires the dead session; we return the error rather than
	// silently re-dialing + re-running (the command may already have run, so
	// auto-retry isn't at-most-once safe). The caller's retry then re-dials
	// because the stale session is gone.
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
	masterLogger := h.dmsgC.MasterLogger()
	if masterLogger != nil {
		log = masterLogger.PackageLogger("dmsg_pty:cli-server")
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

// PKExtractor pulls the remote public key from an accepted conn so
// ListenAndServeNet can drive whitelist authorization on transports
// that aren't dmsg. Returns (pk, true) on success; (zero, false)
// causes the conn to be rejected before any pty handshake happens
// — the same defense-in-depth that the dmsg path's whitelist check
// provides. Callers wrap their listener's conn type (typically
// appnet.SkywireConn) and read the embedded address.
type PKExtractor func(conn net.Conn) (cipher.PubKey, bool)

// ListenAndServeNet serves dmsgpty over an arbitrary net.Listener.
// Generic counterpart of ListenAndServe (which is hard-bound to
// dmsg.Listener for AcceptStream + dmsg-specific error sentinels);
// this method handles only the generic surface: accept → extract PK
// → authorize → fan out to serveConn.
//
// Use case: visor wires a parallel listener on appnet.SkywireNetworker
// so dmsgpty traffic can ride skynet routes in addition to dmsg.
// Each transport gets its own listener call and they run in
// parallel — accepted conns are served via the same mux as the
// dmsg path, so the wire protocol is identical regardless of
// transport.
//
// extractPK must be non-nil; nil short-circuits to a rejected conn
// because skipping whitelist enforcement would silently weaken the
// dmsgpty trust model.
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

// log returns the logging.FieldLogger that should be used for all log outputs.
//
// The direct-TCP host (`cli pty host`, and the sshd command backing it) is
// constructed as NewHost(nil, wl): it serves the dmsgpty protocol over a
// plain TCP listener and never joins the overlay, so there is no dmsg client
// to borrow a logger from. Every other dmsgC read on that path already guards
// for nil; this one did not, and handlePty's teardown goroutine is the first
// caller once a connection closes — so the host panicked after serving
// exactly one session.
func (h *Host) log() logging.FieldLogger {
	if h == nil || h.dmsgC == nil {
		return logging.MustGetLogger("dmsgpty_host")
	}
	return h.dmsgC.Logger().WithField("dmsgpty", "host")
}

/*
	<<< ENDPOINTS >>>
*/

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
		// Persistent path: back the gateway with a registry-tracked session
		// whose pump keeps the shell alive across a dropped stream. On
		// connection teardown we DETACH (keep the shell) instead of Stop
		// (kill it); the GC reaps it if no reattach arrives within the TTL.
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

// ServeProxyConn serves one CLI connection that may only proxy a pty to a
// remote host, never open a local one. The visor uses it for connections on
// its RPC port, which any local user can reach. A target of ownPK is refused
// unless ownPKAllowed, because that loops back to a shell on this machine.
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
