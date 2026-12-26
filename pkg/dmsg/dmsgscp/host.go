// Package dmsgscp pkg/dmsg/dmsgscp/host.go c3-net-dmsg
// scp-over-dmsg. Host accepts dmsg streams on its configured port,
// authorizes the remote PK against an injected Whitelist, reads the
// first line to discover the role the caller wants the host to play
// (SOURCE = caller downloads, SINK = caller uploads), then drives
// the framing accordingly.
//
// The structure deliberately mirrors pkg/dmsg/dmsgpty/host.go — same
// accept loop, same temporary-error retry, same close hooks. The
// big difference is the dispatch: dmsgpty multiplexes RPC endpoints
// over a single yamux-ish mux on each stream; a dmsgscp stream carries
// one request after another until the caller closes it.
package dmsgscp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/routing"
)

// Whitelist is an alias for pty.Whitelist so operators can pass
// the same whitelist instance to both daemons without re-importing.
// We deliberately don't define a new interface here — the contract
// is identical and the indirection would just confuse callers.
type Whitelist = pty.Whitelist

// Host is the listening side of dmsgscp.
type Host struct {
	dmsgC   *dmsg.Client
	wl      Whitelist
	rootDir string

	// PeerSessions, when set before serving, can end a peer's transfers.
	PeerSessions *pty.PeerSessions

	connN atomic.Int32
}

// NewHost creates a new dmsgscp Host with the given dmsg client,
// whitelist, and filesystem root. rootDir is created with 0700
// permissions if it does not already exist — the directory is the
// effective chroot for every served transfer.
func NewHost(dmsgC *dmsg.Client, wl Whitelist, rootDir string) (*Host, error) {
	if dmsgC == nil {
		return nil, errors.New("dmsgscp: nil dmsg client")
	}
	if wl == nil {
		return nil, errors.New("dmsgscp: nil whitelist")
	}
	if rootDir == "" {
		return nil, errors.New("dmsgscp: empty root directory")
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("dmsgscp: resolve root dir: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0700); err != nil {
		return nil, fmt.Errorf("dmsgscp: create root dir: %w", err)
	}
	return &Host{
		dmsgC:   dmsgC,
		wl:      wl,
		rootDir: absRoot,
	}, nil
}

// RootDir returns the filesystem root the host serves from.
func (h *Host) RootDir() string { return h.rootDir }

// ListenAndServe binds the configured dmsg port and serves transfers
// until ctx is canceled or the listener fails permanently. The
// signature and accept-loop pattern intentionally mirror
// pty.Host.ListenAndServe — see that function's comments for
// the rationale on the temporary-error sleep and the close-pipe
// classification.
//
// The accept loop body is shared with ServeListener so the same Host
// can also accept on a skynet listener for dual-transport parity.
func (h *Host) ListenAndServe(ctx context.Context, port uint16) error {
	lis, err := h.dmsgC.Listen(port)
	if err != nil {
		return fmt.Errorf("dmsgscp: listen on dmsg port %d: %w", port, err)
	}
	h.logger().WithField("port", port).WithField("root", h.rootDir).
		Debug("dmsgscp listening on dmsg.")
	return h.ServeListener(ctx, lis)
}

// ServeListener runs the accept loop against a caller-provided
// listener. Used directly by the skynet-mirror goroutine in
// initDmsgpty so the dmsgscp Host serves over BOTH dmsg and the
// skywire router at the same port number. The listener is closed
// when ctx is canceled.
//
// Authorization (whitelist check) happens per-stream and works
// uniformly across listener types because remoteAddrToPK handles
// dmsg.Addr plus both skynet shapes (appnet.Addr direct-transport +
// routing.Addr route-group).
func (h *Host) ServeListener(ctx context.Context, lis net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	log := h.logger()

	go func() {
		<-ctx.Done()
		log.WithError(lis.Close()).Debug("dmsgscp listener closed.")
	}()

	var backoff netutil.AcceptBackoff
	for {
		conn, err := lis.Accept()
		if err != nil {
			log := log.WithError(err)
			if errors.Is(err, io.ErrClosedPipe) ||
				errors.Is(err, dmsg.ErrEntityClosed) ||
				errors.Is(err, net.ErrClosed) {
				log.Debug("dmsgscp: cleanly stopped serving.")
				return nil
			}
			if backoff.Retry(err) {
				log.Warn("dmsgscp: temporary accept error, continuing...")
				continue
			}
			log.Error("dmsgscp: permanent accept error.")
			return err
		}
		backoff.Reset()

		rPK, ok := remoteAddrToPK(conn.RemoteAddr())
		if !ok {
			log.WithField("addr_type", fmt.Sprintf("%T", conn.RemoteAddr())).
				Warn("dmsgscp: cannot extract peer PK from accepted conn; closing.")
			_ = conn.Close() //nolint:errcheck
			continue
		}
		slog := log.WithField("remote_pk", rPK.String())

		if !h.authorize(slog, rPK) {
			// Tell the peer why we're hanging up so the client
			// surface gets a useful error rather than a bare EOF.
			if werr := WriteFatal(conn, "dmsg stream rejected by whitelist"); werr != nil {
				slog.WithError(werr).Debug("dmsgscp: failed to write rejection.")
			}
			if cerr := conn.Close(); cerr != nil {
				slog.WithError(cerr).Debug("dmsgscp: error closing rejected stream.")
			}
			continue
		}

		slog = slog.WithField("conn_id", h.connN.Add(1))
		slog.Debug("dmsgscp: stream accepted.")
		go func(s net.Conn, l logging.FieldLogger) {
			defer h.connN.Add(-1)
			defer h.PeerSessions.Add(rPK, func() { _ = s.Close() })() //nolint:errcheck
			// Checked again, in case the key was removed since the accept.
			if !h.authorize(l, rPK) {
				_ = s.Close() //nolint:errcheck
				return
			}
			h.serve(ctx, l, s)
		}(conn, slog)
	}
}

// remoteAddrToPK extracts a cipher.PubKey from an accepted conn's
// RemoteAddr. Supports dmsg.Addr (dmsg listener) and, for the skynet
// mirror, BOTH address shapes the SkywireNetworker's accepted conns
// carry:
//
//   - appnet.Addr — the direct-transport accept path (a vstream over
//     an existing direct transport to the peer).
//   - routing.Addr — the route-group accept path (DialRoutes →
//     NoiseRouteGroup, whose RemoteAddr resolves to the route
//     descriptor's source).
//
// Recognizing routing.Addr is required for skynet parity: without it,
// every route-group-backed scp conn (including self-dial, which has no
// direct transport and always falls into DialRoutes) is silently
// rejected here and closed, surfacing to the client as a bare EOF on
// the ready-ack. This mirrors the dmsgpty extractor skywireConnPK in
// pkg/visor/init_dmsg_skywire.go, which had the identical fix applied.
// Unrecognized address types return ok=false; the caller logs + closes.
func remoteAddrToPK(addr net.Addr) (cipher.PubKey, bool) {
	switch a := addr.(type) {
	case dmsg.Addr:
		return a.PK, true
	case appnet.Addr:
		return a.PubKey, true
	case routing.Addr:
		return a.PubKey, true
	}
	return cipher.PubKey{}, false
}

// authorize mirrors the dmsgpty implementation byte-for-byte so the
// audit story stays identical between the two daemons.
func (h *Host) authorize(log logging.FieldLogger, rPK cipher.PubKey) bool {
	ok, err := h.wl.Get(rPK)
	if err != nil {
		log.WithError(err).Error("dmsgscp: whitelist error.")
		return false
	}
	if !ok {
		log.Warn("dmsgscp: public key rejected by whitelist.")
		return false
	}
	return true
}

// serve handles one accepted stream end-to-end. It answers one role
// line after another until the client closes the stream, so a folder
// is copied over one connection. Any unexpected I/O failure is logged
// at debug — the client side will surface its own error.
func (h *Host) serve(ctx context.Context, log logging.FieldLogger, conn net.Conn) {
	defer func() {
		if err := conn.Close(); err != nil {
			log.WithError(err).Debug("dmsgscp: stream close error.")
		}
	}()

	r := bufio.NewReader(conn)
	line, err := lineRead(r)
	if err != nil {
		log.WithError(err).Debug("dmsgscp: failed to read role line.")
		_ = WriteFatal(conn, "malformed role line") //nolint:errcheck
		return
	}
	for h.serveRole(ctx, log, conn, r, line) {
		_ = conn.SetReadDeadline(time.Now().Add(DefaultIdleTimeout)) //nolint:errcheck // a failure shows on the read
		if line, err = lineRead(r); err != nil {
			return // the client is done
		}
		_ = conn.SetReadDeadline(time.Time{}) //nolint:errcheck
	}
}

// serveRole answers one role line. It reports whether the stream is at the
// start of a request again.
func (h *Host) serveRole(ctx context.Context, log logging.FieldLogger, conn net.Conn, r *bufio.Reader, line string) bool {
	role, rawPath, err := parseRoleLine(line)
	if err != nil {
		log.WithError(err).WithField("line", line).Warn("dmsgscp: bad role line.")
		_ = WriteFatal(conn, err.Error()) //nolint:errcheck
		return false
	}

	switch role {
	case RoleSource:
		return h.serveSource(ctx, log, conn, r, rawPath)
	case RoleSink:
		return h.serveSink(ctx, log, conn, r, rawPath)
	case RoleList, RoleTree:
		return h.serveList(log, conn, rawPath, role == RoleTree)
	case RoleMkdir:
		return h.serveMkdir(conn, rawPath)
	case RoleGet:
		return h.serveGet(log, conn, rawPath)
	case RolePut:
		return h.servePut(log, conn, r, rawPath)
	default:
		// Already filtered by parseRoleLine, but keep the switch
		// total so a future addition gets caught.
		_ = WriteFatal(conn, roleUnknownText) //nolint:errcheck
		return false
	}
}

// serveList answers a LIST or TREE request: an ack, a line for each path and
// the end line.
func (h *Host) serveList(log logging.FieldLogger, conn net.Conn, pattern string, recursive bool) bool {
	pattern, err := wirePathClean(pattern)
	if err != nil {
		return WriteFatal(conn, "bad path: "+err.Error()) == nil
	}
	fsys := os.DirFS(h.rootDir)
	tops, err := patternPaths(fsys, pattern)
	if errors.Is(err, fs.ErrNotExist) {
		return WriteFatal(conn, notFoundText) == nil
	}
	if err != nil {
		return WriteFatal(conn, "list: "+err.Error()) == nil
	}
	if err := WriteAck(conn); err != nil {
		return false
	}
	w := bufio.NewWriter(conn)
	for _, top := range tops {
		if err := entriesWalk(fsys, top, recursive, func(e Entry) error { return entryWrite(w, e) }); err != nil {
			log.WithError(err).Debug("dmsgscp: list failed.")
			return false
		}
	}
	fmt.Fprintf(w, "%c\n", listEnd) //nolint:errcheck // Flush returns it
	return w.Flush() == nil
}

func (h *Host) serveMkdir(conn net.Conn, name string) bool {
	safePath, err := ResolveSafePath(h.rootDir, name)
	if err != nil {
		return WriteFatal(conn, "bad path: "+err.Error()) == nil
	}
	if err := os.MkdirAll(safePath, 0700); err != nil {
		return WriteFatal(conn, "mkdir: "+err.Error()) == nil
	}
	return WriteAck(conn) == nil
}

// serveSource handles a SOURCE request — the host plays the role of
// the file sender. The wire flow is:
//
//  1. peer dialed and sent  `SOURCE <path>\n`
//  2. host writes `C<mode> <size> <name>\n`
//  3. host reads ack \x00
//  4. host writes <size> bytes
//  5. host writes ack \x00
//  6. host reads ack \x00
//
// Any failure path writes a fatal-prefix line so the client gets a
// human-readable reason. It reports whether the stream is still in step.
func (h *Host) serveSource(_ context.Context, log logging.FieldLogger, conn net.Conn, r *bufio.Reader, name string) bool {
	safePath, err := ResolveSafePath(h.rootDir, name)
	if err != nil {
		log.WithError(err).WithField("name", name).Warn("dmsgscp: path resolution failed.")
		return WriteFatal(conn, "bad path: "+err.Error()) == nil
	}

	info, err := os.Stat(safePath)
	if err != nil {
		log.WithError(err).Debug("dmsgscp: stat failed.")
		return WriteFatal(conn, "stat: "+err.Error()) == nil
	}
	if info.IsDir() {
		return WriteFatal(conn, "it is a folder, use -r to copy it") == nil
	}

	f, err := os.Open(safePath) //nolint:gosec // path validated by ResolveSafePath
	if err != nil {
		return WriteFatal(conn, "open: "+err.Error()) == nil
	}
	defer f.Close() //nolint:errcheck

	if err := WriteFileHeader(conn, info.Mode(), info.Size(), filepath.Base(name)); err != nil {
		log.WithError(err).Debug("dmsgscp: WriteFileHeader failed.")
		return false
	}

	if msg, err := ReadAck(r); err != nil {
		log.WithError(err).WithField("msg", string(msg)).Debug("dmsgscp: peer did not ack header.")
		var fatal *FatalError
		return errors.As(err, &fatal) // it cannot write the file, and can ask for the next
	}

	// io.CopyN exactly the claimed size — guards against runaway
	// writes if Stat lied between the header write and the read.
	if _, err := copyNIdle(conn, f, info.Size(), conn, DefaultIdleTimeout); err != nil {
		log.WithError(err).Debug("dmsgscp: payload copy failed.")
		return false
	}

	if err := WriteAck(conn); err != nil {
		log.WithError(err).Debug("dmsgscp: final ack write failed.")
		return false
	}

	if msg, err := ReadAck(r); err != nil {
		log.WithError(err).WithField("msg", string(msg)).Debug("dmsgscp: peer did not ack payload.")
		return false
	}

	log.WithField("path", safePath).WithField("bytes", info.Size()).Info("dmsgscp: SOURCE complete.")
	return true
}

// serveSink handles a SINK request — the host plays the role of the
// file receiver. The wire flow is:
//
//  1. peer dialed and sent  `SINK <path>\n`
//  2. host writes ack \x00 (ready)
//  3. peer writes `C<mode> <size> <name>\n`
//  4. host writes ack \x00
//  5. peer writes <size> bytes
//  6. peer writes ack \x00
//  7. host writes ack \x00
//
// The destination comes from the SINK path. When that is a folder, the file
// goes into it under the `<name>` of the C-record.
func (h *Host) serveSink(_ context.Context, log logging.FieldLogger, conn net.Conn, r *bufio.Reader, name string) bool {
	safePath, err := ResolveSafePath(h.rootDir, name)
	if err != nil {
		log.WithError(err).WithField("name", name).Warn("dmsgscp: path resolution failed.")
		return WriteFatal(conn, "bad path: "+err.Error()) == nil
	}

	// Ensure the parent dir exists so a SINK request can place files
	// in arbitrary depth under rootDir without the operator having
	// to pre-create the tree.
	if err := os.MkdirAll(filepath.Dir(safePath), 0700); err != nil {
		return WriteFatal(conn, "mkdir: "+err.Error()) == nil
	}

	// Tell the peer we're ready to read the C-record.
	if err := WriteAck(conn); err != nil {
		log.WithError(err).Debug("dmsgscp: ready-ack write failed.")
		return false
	}

	hdr, err := ReadHeader(r)
	if err != nil {
		log.WithError(err).Debug("dmsgscp: ReadHeader failed.")
		_ = WriteFatal(conn, "bad header: "+err.Error()) //nolint:errcheck
		return false
	}
	if hdr.Type == RecordDirStart || hdr.Type == RecordDirEnd {
		_ = WriteFatal(conn, ErrDirNotSupported.Error()) //nolint:errcheck
		return false
	}
	if hdr.Type != RecordFile {
		_ = WriteFatal(conn, "unexpected record type") //nolint:errcheck
		return false
	}

	// A client before 1.3.139 sends the last name of the SINK path here, and
	// did not mean a file of the folder's own name in the folder.
	if info, err := os.Stat(safePath); err == nil && info.IsDir() && hdr.Name != filepath.Base(safePath) {
		if safePath, err = ResolveSafePath(h.rootDir, path.Join(name, path.Base(hdr.Name))); err != nil {
			return WriteFatal(conn, "bad path: "+err.Error()) == nil
		}
	}

	// Open the destination O_TRUNC so a repeat upload overwrites
	// cleanly. Permissions come from the wire-supplied mode masked
	// by 0700 (umask-style) so we never grant world access via a
	// malicious upload.
	mode := hdr.Mode & 0700
	if mode == 0 {
		mode = 0600
	}
	f, err := os.OpenFile(safePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode) //nolint:gosec // path validated
	if err != nil {
		return WriteFatal(conn, "open: "+err.Error()) == nil
	}
	// Close hooks here matter — io.CopyN below can fail mid-write
	// and we want the partial file to be removed rather than left
	// as a confusing artifact.
	cleanup := func(success bool) {
		if cerr := f.Close(); cerr != nil {
			log.WithError(cerr).Debug("dmsgscp: file close error.")
		}
		if !success {
			if rerr := os.Remove(safePath); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				log.WithError(rerr).Debug("dmsgscp: failed to remove partial upload.")
			}
		}
	}

	// Only now, so a client learns why its file cannot be written.
	if err := WriteAck(conn); err != nil {
		log.WithError(err).Debug("dmsgscp: header-ack write failed.")
		cleanup(false)
		return false
	}

	if _, err := copyNIdle(f, r, hdr.Size, conn, DefaultIdleTimeout); err != nil {
		log.WithError(err).Debug("dmsgscp: payload copy failed.")
		cleanup(false)
		return false
	}

	// Read the sender's trailing payload ack.
	if msg, err := ReadAck(r); err != nil {
		log.WithError(err).WithField("msg", string(msg)).Debug("dmsgscp: peer did not send trailing ack.")
		cleanup(false)
		return false
	}

	if err := WriteAck(conn); err != nil {
		log.WithError(err).Debug("dmsgscp: final ack write failed.")
		cleanup(false)
		return false
	}

	cleanup(true)
	log.WithField("path", safePath).WithField("bytes", hdr.Size).Info("dmsgscp: SINK complete.")
	return true
}

// parseRoleLine splits `<ROLE> <path>` and returns the canonical
// role + raw path. Returns a descriptive error suitable for sending
// back over the wire on failure.
func parseRoleLine(line string) (role, path string, err error) {
	// SplitN(2) so a path containing spaces survives.
	parts := strings.SplitN(line, " ", 2)
	if len(parts) != 2 {
		return "", "", errors.New("expected `SOURCE <path>` or `SINK <path>`")
	}
	role = parts[0]
	path = parts[1]
	switch role {
	case RoleSource, RoleSink, RoleList, RoleTree, RoleMkdir, RoleGet, RolePut:
	default:
		return "", "", fmt.Errorf(roleUnknownText+" %q", role)
	}
	if path == "" {
		return "", "", errors.New("empty path")
	}
	return role, path, nil
}

// logger returns the field-logger used for all server-side log lines.
func (h *Host) logger() logging.FieldLogger {
	if ml := h.dmsgC.MasterLogger(); ml != nil {
		return ml.PackageLogger("dmsg_scp")
	}
	return logging.MustGetLogger("dmsg_scp")
}
