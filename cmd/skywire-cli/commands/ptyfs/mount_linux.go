//go:build linux

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_linux.go c4-vis-cli
// FUSE mount + unmount for the ptyfs subsystem. Maps each FUSE op
// onto the matching github.com/pkg/sftp call.
//
// Layering: dmsgpty-tcp noise stream  →  sftp.Client  →  sftpNode
// (fs.InodeEmbedder)  →  hanwen/go-fuse server  →  kernel.
//
// Scope for v1: rw mount of the remote process's filesystem view as
// seen by the host's user (no chroot, no per-mount allowlist) — same
// gating model as the interactive pty subsystem. Symlinks are
// followed via Readlink; xattrs / fifos / sockets / devices are not
// exposed (the standard ptyfs feature set; we can extend in a
// follow-up if a use case shows up).
package cliptyfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/pkg/sftp"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// mountCmd flag storage.
var (
	mountReadOnly   bool
	mountDebug      bool
	mountAttrTTL    time.Duration
	mountEntryTTL   time.Duration
	mountRemoteRoot string
	mountStandalone bool
)

func init() {
	mountCmd.Flags().SortFlags = false
	mountCmd.Flags().BoolVar(&mountStandalone, "standalone", false,
		"dmsg-standalone: dial over an ephemeral dmsg client instead of bridging through the local visor (peer must whitelist --sk; default uses the visor)")
	mountCmd.Flags().BoolVar(&mountReadOnly, "ro", false,
		"mount read-only (writes return EROFS)")
	mountCmd.Flags().BoolVar(&mountDebug, "debug", false,
		"verbose FUSE debug logging to stderr")
	mountCmd.Flags().DurationVar(&mountAttrTTL, "attr-ttl", 1*time.Second,
		"how long the kernel may cache stat results (longer = faster ls/stat, staler attrs)")
	mountCmd.Flags().DurationVar(&mountEntryTTL, "entry-ttl", 1*time.Second,
		"how long the kernel may cache directory-entry lookups")
	mountCmd.Flags().StringVar(&mountRemoteRoot, "remote-root", "/",
		"absolute path on the remote to expose as the mount root")
	mountCmd.Flags().BoolVar(&mountPersist, "persist", false, mountPersistUsage)
	RootCmd.AddCommand(mountCmd, umountCmd)
}

var mountCmd = &cobra.Command{
	Use:   "mount <pk>[@<host>:<port>] <mountpoint>",
	Short: "Mount a peer visor's filesystem over the sftp subsystem",
	Long: `mount requests the peer's dmsgpty sftp subsystem and exposes the
remote filesystem at <mountpoint> via FUSE. Three transport modes,
selected by the target shape and the --standalone flag:

  via-visor (default)   target is a bare <pk>. The LOCAL visor opens a
                        dmsg stream to the peer's dmsgpty (port 22) using
                        its OWN authorized client and bridges it here, so
                        a hypervisor can mount a managed visor with no
                        extra whitelist entry and no standalone daemon:
                          skywire cli pty fs mount <pk> ~/mnt/peer

  dmsg-standalone       bare <pk> with --standalone. Dials over a fresh
                        ephemeral dmsg client (no visor needed); the peer
                        must whitelist the client key, so pin one with
                        --sk:
                          skywire cli pty fs mount --standalone --sk <sk> <pk> ~/mnt/peer

  standalone-tcp        target is <pk>@<host>:<port> (optionally tcp://).
                        Direct noise-XK TCP to the peer's pty-host TCP
                        listener (cli pty host):
                          skywire cli pty fs mount <pk>@1.2.3.4:2022 ~/mnt/peer

Unified transport (--transport, default auto):
  auto|dmsg  via-visor bridge (default). dmsg://<pk> selects it too.
  tcp        direct-TCP; a <pk>@host:port target (or tcp://<pk>@host:port)
             selects it automatically.
  skynet     not wired yet (no skynet-via-visor sftp bridge) — errors.
--standalone still forces the dmsg-standalone client path on a bare <pk>.
A target scheme that disagrees with an explicit --transport errors.

Runs in the foreground. Send SIGINT (Ctrl-C) or SIGTERM to unmount
and exit. With --persist the mount is saved in the visor config instead,
and the visor process mounts it now and at every start (bare <pk> only).
List or remove saved mounts with 'pty fs mounts'.`,
	Args:                  cobra.ExactArgs(2),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		target := args[0]
		mountpoint := args[1]

		if mountPersist {
			if mountStandalone || ptyfsTransport == internal.TransportTCP {
				return fmt.Errorf("ptyfs: --persist mounts through the visor; it takes no --standalone or tcp transport")
			}
			_, rest := internal.SplitTargetScheme(target)
			m, err := mountsEntry(rest, mountpoint, mountRemoteRoot, mountReadOnly)
			if err != nil {
				return err
			}
			return mountsSave(cmd, m)
		}

		// Pre-flight the mountpoint so the FUSE error doesn't bury the
		// real cause ("does not exist" / "not a directory").
		if st, err := os.Stat(mountpoint); err != nil {
			return fmt.Errorf("ptyfs: mountpoint %q: %w", mountpoint, err)
		} else if !st.IsDir() {
			return fmt.Errorf("ptyfs: mountpoint %q is not a directory", mountpoint)
		}

		ctx, cancel := cmdutil.SignalContext(cmd.Context(), nil)
		defer cancel()

		// A <scheme>:// prefix selects the transport; a bare
		// <pk>@host:port still implies tcp. dmsg://<pk> is via-visor (or
		// dmsg-standalone with --standalone); skynet is not wired here.
		scheme, rest := internal.SplitTargetScheme(target)
		targetScheme := scheme
		if targetScheme == "" && strings.Contains(rest, "@") {
			targetScheme = internal.TransportTCP
		}
		eff, err := internal.ResolveTransport(ptyfsTransport, cmd.Flags().Changed("transport"), targetScheme)
		if err != nil {
			return fmt.Errorf("ptyfs: %w", err)
		}

		// --visor-key is canonical; --no-visor-key is the hidden opt-out
		// alias. --visor-key wins when both are set. Consulted only on
		// the direct-TCP path — the dmsg paths never borrow the visor key
		// (a second client on the visor's PK collides in dmsg discovery).
		useVisorKey := ptyfsVisorKey
		if !cmd.Flags().Changed("visor-key") && cmd.Flags().Changed("no-visor-key") {
			useVisorKey = !ptyfsNoVisor
		}

		switch eff {
		case internal.TransportSkynet:
			return fmt.Errorf("ptyfs: --transport skynet not wired yet (no skynet-via-visor sftp bridge); use dmsg|auto (via-visor), --standalone (dmsg-standalone), or tcp")

		case internal.TransportTCP:
			// standalone-tcp: direct noise-XK TCP to the peer's pty-host.
			if mountStandalone {
				return fmt.Errorf("ptyfs: --standalone is for the bare-<pk> dmsg path; a <pk>@host:port target is already standalone TCP")
			}
			dest := injectDefaultPort(rest, ptyfsDefPort)
			rPK, addr, err := parsePTYFSDestination(dest)
			if err != nil {
				return err
			}
			myPK, mySK := resolvePTYFSIdentity(ptyfsSK, useVisorKey)
			dial := func() (io.ReadWriteCloser, error) { return pty.DialSftpTCP(ctx, addr, myPK, mySK, rPK) }
			return runMount(ctx, dial, rPK, mountpoint, fmt.Sprintf("%s@%s (tcp)", rPK, addr), mountFlagOptions())

		default:
			// via-visor (auto/dmsg) or dmsg-standalone (--standalone).
			if mountStandalone {
				// dmsg-standalone: ephemeral dmsg client. NEVER the visor
				// SK here — a second client registering the visor's PK
				// collides with the running visor in dmsg discovery.
				rPK, err := parseBarePK(rest)
				if err != nil {
					return err
				}
				myPK, mySK := resolvePTYFSIdentity(ptyfsSK, false)
				dmsgC, stop, err := startPTYFSDmsgClient(ctx, myPK, mySK)
				if err != nil {
					return err
				}
				defer stop()
				dial := func() (io.ReadWriteCloser, error) { return pty.DialSftpDmsg(ctx, dmsgC, rPK, skyenv.DmsgPtyPort) }
				return runMount(ctx, dial, rPK, mountpoint, fmt.Sprintf("%s (dmsg-standalone)", rPK), mountFlagOptions())
			}

			// via-visor: bridge through the LOCAL visor's authorized dmsg
			// client to the peer's dmsgpty (port 22). No CLI key needs
			// whitelisting and there's no discovery collision — the visor
			// (e.g. the hypervisor) is already authorized to the peer.
			rPK, err := parseBarePK(rest)
			if err != nil {
				return err
			}
			dial := func() (io.ReadWriteCloser, error) {
				conn, err := clirpc.BridgeConn(0 /* dmsg */, rPK, skyenv.DmsgPtyPort)
				if err != nil {
					return nil, fmt.Errorf("ptyfs: via-visor bridge (is the local visor running? add --standalone for a visorless dmsg dial): %w", err)
				}
				rwc, err := pty.OpenSftpConn(conn)
				if err != nil {
					_ = conn.Close() //nolint:errcheck,gosec
					return nil, err
				}
				return rwc, nil
			}
			return runMount(ctx, dial, rPK, mountpoint, fmt.Sprintf("%s (via-visor)", rPK), mountFlagOptions())
		}
	},
}

// parseBarePK parses a bare 66-hex public key target (the via-visor and
// dmsg-standalone forms), with an error that points at the TCP form.
func parseBarePK(target string) (cipher.PubKey, error) {
	var pk cipher.PubKey
	if err := pk.Set(strings.TrimSpace(target)); err != nil {
		return cipher.PubKey{}, fmt.Errorf("ptyfs: target %q must be a bare 66-hex pk (via-visor / --standalone) or <pk>@host:port (tcp): %w", target, err)
	}
	return pk, nil
}

var umountCmd = &cobra.Command{
	Use:                   "umount <mountpoint>",
	Short:                 "Unmount a previously-mounted pty fs (calls fusermount -u)",
	Args:                  cobra.ExactArgs(1),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	RunE: func(_ *cobra.Command, args []string) error {
		out, err := exec.Command("fusermount", "-u", args[0]).CombinedOutput() //nolint:gosec // fusermount is a fixed system binary; only the user-supplied mountpoint flows in as an arg, same trust model as cli pty shell / cli pty fs mount
		if err != nil {
			return fmt.Errorf("ptyfs umount %s: %w (%s)", args[0], err, string(out))
		}
		return nil
	},
}

// mountOptions are the per-mount settings runMount reads.
type mountOptions struct {
	remoteRoot        string
	readOnly, debug   bool
	attrTTL, entryTTL time.Duration
}

// mountFlagOptions returns the mount command's flags as mountOptions.
func mountFlagOptions() mountOptions {
	return mountOptions{remoteRoot: mountRemoteRoot, readOnly: mountReadOnly, debug: mountDebug,
		attrTTL: mountAttrTTL, entryTTL: mountEntryTTL}
}

// MountRun mounts m for the visor (visor.Options.PtyFsMountRun). dial opens
// the visor's own stream to the peer's pty port.
func MountRun(ctx context.Context, m visorconfig.PtyFsMount, dial func() (net.Conn, error)) error {
	if _, err := os.Stat(m.Dir); errors.Is(err, syscall.ENOTCONN) {
		// A mount left by a visor that did not stop cleanly.
		_, _ = exec.Command("fusermount", "-uz", m.Dir).CombinedOutput() //nolint:errcheck,gosec // fixed system binary, the dir is from the visor config
	}
	if err := os.MkdirAll(m.Dir, 0o750); err != nil {
		return fmt.Errorf("ptyfs: mountpoint %s: %w", m.Dir, err)
	}
	sftpDial := func() (io.ReadWriteCloser, error) {
		conn, err := dial()
		if err != nil {
			return nil, err
		}
		rwc, err := pty.OpenSftpConn(conn)
		if err != nil {
			_ = conn.Close() //nolint:errcheck,gosec
			return nil, err
		}
		return rwc, nil
	}
	mo := mountOptions{remoteRoot: m.RemoteRoot, readOnly: m.ReadOnly, attrTTL: time.Second, entryTTL: time.Second}
	return runMount(ctx, sftpDial, m.PK, m.Dir, fmt.Sprintf("%s (visor)", m.PK), mo)
}

// runMount wires an already-open sftp-subsystem stream → sftp.Client →
// FUSE mount and blocks until ctx fires (Ctrl-C). The caller dialed +
// ran the sftp-subsystem handshake (one of the three transport modes);
// rwc is positioned at the start of the sftp byte protocol. display is
// a human label for the mounted-confirmation line. On exit it unmounts
// cleanly via Server.Unmount() before returning.
func runMount(
	ctx context.Context,
	dial func() (io.ReadWriteCloser, error),
	rPK cipher.PubKey,
	mountpoint string,
	display string,
	mo mountOptions,
) error {
	sr := &sftpRoot{dial: dial, remoteRoot: path.Clean(mountpoint_remote_default(mo.remoteRoot))}
	if _, _, err := sr.session(); err != nil {
		return fmt.Errorf("ptyfs: sftp handshake: %w", err)
	}
	defer sr.close()

	root := &sftpNode{root: sr}

	opts := &fs.Options{
		AttrTimeout:  &mo.attrTTL,
		EntryTimeout: &mo.entryTTL,
	}
	opts.MountOptions.Debug = mo.debug
	opts.MountOptions.Name = "skywire-ptyfs"
	opts.MountOptions.FsName = rPK.String()
	if mo.readOnly {
		opts.MountOptions.Options = append(opts.MountOptions.Options, "ro")
	}

	server, err := fs.Mount(mountpoint, root, opts)
	if err != nil {
		return fmt.Errorf("ptyfs: FUSE mount %s: %w", mountpoint, err)
	}
	cmdutil.Eprintf("ptyfs: mounted %s -> %s (remote-root=%s)\n", mountpoint, display, root.root.remoteRoot) //nolint:errcheck

	// Either the caller's ctx fires (Ctrl-C) or the kernel unmounts
	// out from under us (e.g. external `fusermount -u`). Wait for
	// either + tear down cleanly.
	done := make(chan struct{})
	go func() {
		server.Wait()
		close(done)
	}()

	// Reinforce signal handling in case the parent cmd's signal
	// context doesn't catch SIGTERM cleanly under exec wrappers.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case <-ctx.Done():
	case <-sigCh:
	case <-done:
		return nil
	}
	if err := server.Unmount(); err != nil {
		cmdutil.Eprintf("ptyfs: unmount returned: %v (falling back to fusermount -u)\n", err) //nolint:errcheck
		_, _ = exec.Command("fusermount", "-u", mountpoint).CombinedOutput()                  //nolint:errcheck,gosec // fixed system binary, mountpoint is the operator-supplied path we just unmounted
	}
	return nil
}

// mountpoint_remote_default keeps the explicit "/" default obvious in
// runMount; if the user passes a relative remote-root we still serve
// that path verbatim (sftp resolves it relative to the user's home).
func mountpoint_remote_default(p string) string {
	if p == "" {
		return "/"
	}
	return p
}

// startPTYFSDmsgClient brings up an ephemeral dmsg client for the
// dmsg-standalone mount mode, mirroring the dmsg curl helper. Returns
// the client + a stop func; the caller defers stop. The pk/sk are a
// throwaway or --sk-pinned identity — NOT the visor's, which would
// collide with the running visor in dmsg discovery.
func startPTYFSDmsgClient(ctx context.Context, pk cipher.PubKey, sk cipher.SecKey) (*dmsg.Client, func(), error) {
	log := logging.MustGetLogger("ptyfs-dmsg")
	// Bootstrap with the embedded prod server set + dmsg-only Entry()
	// fallback. No plain-HTTP egress to dmsg-discovery occurs.
	bootstrap, err := dmsgboot.BootstrapDmsg(ctx, log, pk, sk, dmsg.Prod.DmsgServers,
		"", deployment.Prod.DmsgDiscoveryDmsg, "")
	if err != nil {
		return nil, nil, fmt.Errorf("ptyfs: dmsg bootstrap: %w", err)
	}
	select {
	case <-ctx.Done():
		bootstrap.Close()
		return nil, nil, ctx.Err()
	case <-bootstrap.Client.Ready():
		log.Debug("dmsg client ready")
	case <-time.After(30 * time.Second):
		bootstrap.Close()
		return nil, nil, fmt.Errorf("ptyfs: timeout waiting for dmsg client")
	}
	return bootstrap.Client, bootstrap.Close, nil
}

// sftpRoot is the per-mount state shared by every sftpNode in the tree: the
// sftp session, redialed when it drops, and the remote root node paths are
// rooted at.
type sftpRoot struct {
	dial       func() (io.ReadWriteCloser, error)
	remoteRoot string

	mu  sync.Mutex
	cli *sftp.Client
	gen int // bumped per session
}

// session returns the live sftp client, dialing a new one if the last was lost.
func (r *sftpRoot) session() (*sftp.Client, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cli != nil {
		return r.cli, r.gen, nil
	}
	rwc, err := r.dial()
	if err != nil {
		return nil, r.gen, err
	}
	c, err := sftp.NewClientPipe(rwc, rwc)
	if err != nil {
		_ = rwc.Close() //nolint:errcheck,gosec
		return nil, r.gen, err
	}
	r.cli = c
	r.gen++
	if r.gen > 1 {
		cmdutil.Eprintln("ptyfs: reconnected to the peer") //nolint:errcheck
	}
	return c, r.gen, nil
}

// lost drops session gen, so the next call dials a new one.
func (r *sftpRoot) lost(gen int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen == gen && r.cli != nil {
		_ = r.cli.Close() //nolint:errcheck,gosec
		r.cli = nil
	}
}

func (r *sftpRoot) close() {
	r.lost(r.gen)
}

// sessionGone reports an error that means the connection failed, not the
// request.
func sessionGone(err error) bool {
	return errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)
}

// do runs fn on the session, redialing once if the session was lost.
func (r *sftpRoot) do(fn func(c *sftp.Client) error) error {
	return r.doGen(func(c *sftp.Client, _ int) error { return fn(c) })
}

// doGen is do, also telling fn which session it runs on.
func (r *sftpRoot) doGen(fn func(c *sftp.Client, gen int) error) error {
	for attempt := 0; ; attempt++ {
		c, gen, err := r.session()
		if err != nil {
			return err
		}
		err = fn(c, gen)
		if err != nil && sessionGone(err) && attempt == 0 {
			r.lost(gen)
			continue
		}
		return err
	}
}

func (r *sftpRoot) lstat(p string) (fi os.FileInfo, err error) {
	err = r.do(func(c *sftp.Client) error { fi, err = c.Lstat(p); return err })
	return fi, err
}

func (r *sftpRoot) readDir(p string) (fis []os.FileInfo, err error) {
	err = r.do(func(c *sftp.Client) error { fis, err = c.ReadDir(p); return err })
	return fis, err
}

func (r *sftpRoot) readLink(p string) (s string, err error) {
	err = r.do(func(c *sftp.Client) error { s, err = c.ReadLink(p); return err })
	return s, err
}

func (r *sftpRoot) openFile(p string, flags int) (*sftpHandle, error) {
	h := &sftpHandle{root: r, path: p, flags: flags}
	err := r.doGen(func(c *sftp.Client, gen int) error {
		f, err := c.OpenFile(p, flags)
		if err != nil {
			return err
		}
		h.f, h.gen = f, gen
		return nil
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

// sftpNode is one inode in the FUSE tree. relPath is the path
// relative to the mount's remoteRoot; the absolute remote path is
// joined on demand to keep the node small and to make rename / move
// work without rewriting every descendant.
type sftpNode struct {
	fs.Inode
	root    *sftpRoot
	relPath string
}

// remotePath returns the absolute remote path this inode refers to.
func (n *sftpNode) remotePath() string {
	if n.relPath == "" {
		return n.root.remoteRoot
	}
	return path.Join(n.root.remoteRoot, n.relPath)
}

// childRelPath joins this node's relPath with name without leaving
// the relative-root invariant intact.
func (n *sftpNode) childRelPath(name string) string {
	if n.relPath == "" {
		return name
	}
	return path.Join(n.relPath, name)
}

// fillAttrFromFileInfo copies sftp.FileInfo attrs into a fuse.Attr.
func fillAttrFromFileInfo(fi os.FileInfo, a *fuse.Attr) {
	a.Mode = uint32(fi.Mode().Perm())
	switch {
	case fi.Mode().IsDir():
		a.Mode |= syscall.S_IFDIR
	case fi.Mode()&os.ModeSymlink != 0:
		a.Mode |= syscall.S_IFLNK
	default:
		a.Mode |= syscall.S_IFREG
	}
	a.Size = uint64(fi.Size()) //nolint:gosec // os.FileInfo.Size is int64, FUSE attr expects uint64; negative sizes don't occur for valid files
	mtime := fi.ModTime()
	a.Mtime = uint64(mtime.Unix())           //nolint:gosec // unix epoch fits uint64 well past year 9999
	a.Mtimensec = uint32(mtime.Nanosecond()) //nolint:gosec // Nanosecond is [0, 1e9), fits uint32
	a.Atime = a.Mtime
	a.Atimensec = a.Mtimensec
	a.Ctime = a.Mtime
	a.Ctimensec = a.Mtimensec
}

var (
	_ fs.NodeLookuper   = (*sftpNode)(nil)
	_ fs.NodeGetattrer  = (*sftpNode)(nil)
	_ fs.NodeReaddirer  = (*sftpNode)(nil)
	_ fs.NodeOpener     = (*sftpNode)(nil)
	_ fs.NodeCreater    = (*sftpNode)(nil)
	_ fs.NodeMkdirer    = (*sftpNode)(nil)
	_ fs.NodeUnlinker   = (*sftpNode)(nil)
	_ fs.NodeRmdirer    = (*sftpNode)(nil)
	_ fs.NodeRenamer    = (*sftpNode)(nil)
	_ fs.NodeReadlinker = (*sftpNode)(nil)
	_ fs.NodeSetattrer  = (*sftpNode)(nil)
)

func (n *sftpNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	rel := n.childRelPath(name)
	abs := path.Join(n.root.remoteRoot, rel)
	fi, err := n.root.lstat(abs)
	if err != nil {
		return nil, sftpToErrno(err)
	}
	fillAttrFromFileInfo(fi, &out.Attr)
	child := &sftpNode{root: n.root, relPath: rel}
	stable := fs.StableAttr{Mode: out.Attr.Mode & syscall.S_IFMT}
	return n.NewInode(ctx, child, stable), 0
}

func (n *sftpNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	fi, err := n.root.lstat(n.remotePath())
	if err != nil {
		return sftpToErrno(err)
	}
	fillAttrFromFileInfo(fi, &out.Attr)
	return 0
}

func (n *sftpNode) Readdir(_ context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := n.root.readDir(n.remotePath())
	if err != nil {
		return nil, sftpToErrno(err)
	}
	list := make([]fuse.DirEntry, 0, len(entries))
	for _, e := range entries {
		var typ uint32
		switch {
		case e.IsDir():
			typ = syscall.S_IFDIR
		case e.Mode()&os.ModeSymlink != 0:
			typ = syscall.S_IFLNK
		default:
			typ = syscall.S_IFREG
		}
		list = append(list, fuse.DirEntry{
			Mode: typ,
			Name: e.Name(),
		})
	}
	return fs.NewListDirStream(list), 0
}

func (n *sftpNode) Open(_ context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	h, err := n.root.openFile(n.remotePath(), int(flags))
	if err != nil {
		return nil, 0, sftpToErrno(err)
	}
	return h, 0, 0
}

func (n *sftpNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	rel := n.childRelPath(name)
	abs := path.Join(n.root.remoteRoot, rel)
	// Caller's flags already carry the access mode (O_RDONLY/O_WRONLY/
	// O_RDWR in the low 2 bits) and likely O_TRUNC; we only need to
	// ensure O_CREATE is on. Forcing O_RDWR alongside an existing
	// O_WRONLY would OR access-mode bits 1|2=3, which is undefined.
	// pkg/sftp's OpenFile takes no mode arg — Chmod afterwards applies
	// the requested perms.
	h, err := n.root.openFile(abs, int(flags)|os.O_CREATE)
	if err != nil {
		return nil, nil, 0, sftpToErrno(err)
	}
	if mode != 0 {
		_ = n.root.do(func(c *sftp.Client) error { return c.Chmod(abs, os.FileMode(mode&0o7777)) }) //nolint:errcheck,gosec
	}
	fi, err := n.root.lstat(abs)
	if err != nil {
		_ = h.Release(context.Background()) //nolint:errcheck
		return nil, nil, 0, sftpToErrno(err)
	}
	fillAttrFromFileInfo(fi, &out.Attr)
	child := &sftpNode{root: n.root, relPath: rel}
	stable := fs.StableAttr{Mode: out.Attr.Mode & syscall.S_IFMT}
	return n.NewInode(ctx, child, stable), h, 0, 0
}

func (n *sftpNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	rel := n.childRelPath(name)
	abs := path.Join(n.root.remoteRoot, rel)
	if err := n.root.do(func(c *sftp.Client) error { return c.Mkdir(abs) }); err != nil {
		return nil, sftpToErrno(err)
	}
	if mode != 0 {
		_ = n.root.do(func(c *sftp.Client) error { return c.Chmod(abs, os.FileMode(mode&0o7777)) }) //nolint:errcheck,gosec
	}
	fi, err := n.root.lstat(abs)
	if err != nil {
		return nil, sftpToErrno(err)
	}
	fillAttrFromFileInfo(fi, &out.Attr)
	child := &sftpNode{root: n.root, relPath: rel}
	stable := fs.StableAttr{Mode: out.Attr.Mode & syscall.S_IFMT}
	return n.NewInode(ctx, child, stable), 0
}

func (n *sftpNode) Unlink(_ context.Context, name string) syscall.Errno {
	if err := n.root.do(func(c *sftp.Client) error { return c.Remove(path.Join(n.remotePath(), name)) }); err != nil {
		return sftpToErrno(err)
	}
	return 0
}

func (n *sftpNode) Rmdir(_ context.Context, name string) syscall.Errno {
	if err := n.root.do(func(c *sftp.Client) error { return c.RemoveDirectory(path.Join(n.remotePath(), name)) }); err != nil {
		return sftpToErrno(err)
	}
	return 0
}

func (n *sftpNode) Rename(_ context.Context, name string, newParent fs.InodeEmbedder, newName string, _ uint32) syscall.Errno {
	np, ok := newParent.(*sftpNode)
	if !ok {
		return syscall.EXDEV
	}
	oldAbs := path.Join(n.remotePath(), name)
	newAbs := path.Join(np.remotePath(), newName)
	if err := n.root.do(func(c *sftp.Client) error { return c.Rename(oldAbs, newAbs) }); err != nil {
		return sftpToErrno(err)
	}
	return 0
}

func (n *sftpNode) Readlink(_ context.Context) ([]byte, syscall.Errno) {
	target, err := n.root.readLink(n.remotePath())
	if err != nil {
		return nil, sftpToErrno(err)
	}
	return []byte(target), 0
}

func (n *sftpNode) Setattr(_ context.Context, _ fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	abs := n.remotePath()
	if mode, ok := in.GetMode(); ok {
		if err := n.root.do(func(c *sftp.Client) error { return c.Chmod(abs, os.FileMode(mode&0o7777)) }); err != nil {
			return sftpToErrno(err)
		}
	}
	if size, ok := in.GetSize(); ok {
		if err := n.root.do(func(c *sftp.Client) error { return c.Truncate(abs, int64(size)) }); err != nil { //nolint:gosec // FUSE size is uint64; sftp.Truncate takes int64. File sizes above 2^63 don't occur in practice
			return sftpToErrno(err)
		}
	}
	// Mtime/Atime: sftp.Client.Chtimes wraps SETSTAT with both.
	mtime, mtimeOK := in.GetMTime()
	atime, atimeOK := in.GetATime()
	if mtimeOK || atimeOK {
		if !mtimeOK {
			mtime = time.Now()
		}
		if !atimeOK {
			atime = time.Now()
		}
		if err := n.root.do(func(c *sftp.Client) error { return c.Chtimes(abs, atime, mtime) }); err != nil {
			return sftpToErrno(err)
		}
	}
	fi, err := n.root.lstat(abs)
	if err != nil {
		return sftpToErrno(err)
	}
	fillAttrFromFileInfo(fi, &out.Attr)
	return 0
}

// sftpHandle is the FileHandle backing one Open/Create. When the session it
// was opened on is lost, it reopens the file on the new one: FUSE reads and
// writes carry their own offsets, so nothing else needs restoring.
type sftpHandle struct {
	root  *sftpRoot
	path  string
	flags int

	mu  sync.Mutex
	f   *sftp.File
	gen int
}

var (
	_ fs.FileReader   = (*sftpHandle)(nil)
	_ fs.FileWriter   = (*sftpHandle)(nil)
	_ fs.FileReleaser = (*sftpHandle)(nil)
	_ fs.FileFlusher  = (*sftpHandle)(nil)
)

// with runs fn on the file, reopening it on a new session if needed.
func (h *sftpHandle) with(fn func(f *sftp.File) error) error {
	return h.root.doGen(func(c *sftp.Client, gen int) error {
		h.mu.Lock()
		if h.gen != gen {
			// Already created and maybe written: reopen it as it is.
			f, err := c.OpenFile(h.path, h.flags&^(os.O_CREATE|os.O_EXCL|os.O_TRUNC))
			if err != nil {
				h.mu.Unlock()
				return err
			}
			if h.f != nil {
				_ = h.f.Close() //nolint:errcheck,gosec
			}
			h.f, h.gen = f, gen
		}
		f := h.f
		h.mu.Unlock()
		return fn(f)
	})
}

func (h *sftpHandle) Read(_ context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	var n int
	err := h.with(func(f *sftp.File) error {
		var err error
		n, err = f.ReadAt(dest, off)
		if err == io.EOF {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, sftpToErrno(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *sftpHandle) Write(_ context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	var n int
	err := h.with(func(f *sftp.File) error {
		var err error
		n, err = f.WriteAt(data, off)
		return err
	})
	if err != nil {
		return uint32(n), sftpToErrno(err) //nolint:gosec // WriteAt returns int <= len(data), FUSE limits per-write to max_write (typically <= 128 KiB)
	}
	return uint32(n), 0 //nolint:gosec // same: int n bounded by FUSE max_write
}

func (h *sftpHandle) Release(_ context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.f == nil {
		return 0
	}
	err := h.f.Close()
	h.f = nil
	if err != nil && !sessionGone(err) {
		return sftpToErrno(err)
	}
	return 0
}

func (h *sftpHandle) Flush(_ context.Context) syscall.Errno {
	// sftp.File has no separate flush; data is committed on each
	// WriteAt. Returning 0 is correct.
	return 0
}

// sftpToErrno maps an sftp.Client error to the closest syscall.Errno
// the kernel expects. The sftp library wraps the SSH-FX status codes
// into *sftp.StatusError; we keep the mapping narrow and fall back
// to EIO for the unfamiliar cases.
func sftpToErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	if errno, ok := err.(syscall.Errno); ok {
		return errno
	}
	if errors.Is(err, os.ErrNotExist) {
		return syscall.ENOENT
	}
	if errors.Is(err, os.ErrPermission) {
		return syscall.EACCES
	}
	if errors.Is(err, os.ErrExist) {
		return syscall.EEXIST
	}
	// sftp.ErrSshFxNoSuchFile / similar are unwrapped via os.Is* above
	// in current pkg/sftp; everything else surfaces as EIO so the
	// shell tooling shows a clear "I/O error" rather than masking the
	// failure as ENOENT.
	return syscall.EIO
}
