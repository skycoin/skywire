// Package dmsgscp pkg/dmsg/dmsgscp/host.go c3-net-dmsg
//
// scp over dmsg, host side. It authorizes the remote PK, reads the role line and serves one
// request after another per stream. The accept loop mirrors pty/host.go.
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

// Whitelist is an alias for pty.Whitelist, so one instance can serve both daemons.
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

// NewHost creates a Host rooted at rootDir, creating it with 0700 if missing. Every transfer
// is confined to it.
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

// ListenAndServe serves the dmsg port until ctx is canceled or the listener fails for good,
// in the same way as pty.Host.ListenAndServe.
func (h *Host) ListenAndServe(ctx context.Context, port uint16) error {
	lis, err := h.dmsgC.Listen(port)
	if err != nil {
		return fmt.Errorf("dmsgscp: listen on dmsg port %d: %w", port, err)
	}
	h.logger().WithField("port", port).WithField("root", h.rootDir).
		Debug("dmsgscp listening on dmsg.")
	return h.ServeListener(ctx, lis)
}

// ServeListener runs the accept loop on lis, such as a skynet mirror, and closes it when ctx
// is canceled. The whitelist is checked per stream.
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

// remoteAddrToPK gets the PK from dmsg.Addr, appnet.Addr or routing.Addr. Without the last,
// route-group conns are rejected and the client sees EOF.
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

// serve answers role lines on one stream until the client closes it, so a folder goes over
// one connection. I/O errors are logged at debug.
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

// serveSource sends a file as C header, ack, payload, ack. Failures write a fatal line. It
// reports whether the stream is still in step.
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

// serveSink receives a file after a ready ack. The destination is the SINK path, or the
// C-record name inside it when it is a folder.
func (h *Host) serveSink(_ context.Context, log logging.FieldLogger, conn net.Conn, r *bufio.Reader, name string) bool {
	safePath, err := ResolveSafePath(h.rootDir, name)
	if err != nil {
		log.WithError(err).WithField("name", name).Warn("dmsgscp: path resolution failed.")
		return WriteFatal(conn, "bad path: "+err.Error()) == nil
	}

	// Create the parent dir, so SINK can place files at any depth under rootDir.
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

	// Mask the wire mode by 0700 so an upload never grants group or world access.
	mode := hdr.Mode & 0700
	if mode == 0 {
		mode = 0600
	}
	f, err := partialFileCreate(safePath, mode)
	if err != nil {
		return WriteFatal(conn, "open: "+err.Error()) == nil
	}
	defer f.Discard()

	// Only now, so a client learns why its file cannot be written.
	if err := WriteAck(conn); err != nil {
		log.WithError(err).Debug("dmsgscp: header-ack write failed.")
		return false
	}

	if _, err := copyNIdle(f, r, hdr.Size, conn, DefaultIdleTimeout); err != nil {
		log.WithError(err).Debug("dmsgscp: payload copy failed.")
		return false
	}

	// Read the sender's trailing payload ack.
	if msg, err := ReadAck(r); err != nil {
		log.WithError(err).WithField("msg", string(msg)).Debug("dmsgscp: peer did not send trailing ack.")
		return false
	}

	if err := f.Commit(); err != nil {
		log.WithError(err).Debug("dmsgscp: file not saved.")
		return WriteFatal(conn, "save: "+err.Error()) == nil
	}
	if err := WriteAck(conn); err != nil {
		log.WithError(err).Debug("dmsgscp: final ack write failed.")
		return false
	}
	log.WithField("path", safePath).WithField("bytes", hdr.Size).Info("dmsgscp: SINK complete.")
	return true
}

// parseRoleLine splits `<ROLE> <path>`. Its error is suitable to send back over the wire.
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
