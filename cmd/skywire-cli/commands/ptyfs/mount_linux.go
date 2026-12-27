//go:build linux && !android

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
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/pkg/sftp"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/androidenv"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/readahead"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/writebehind"
)

// mountCmd flag storage.
var (
	mountReadOnly   bool
	mountDebug      bool
	mountAttrTTL    time.Duration
	mountEntryTTL   time.Duration
	mountRemoteRoot string
	mountStandalone bool
	mountLocalUser  string
	mountRemoteUser string
)

// mountCommandsAdd registers mount and umount on RootCmd. The init in
// ptyfs.go calls it.
func mountCommandsAdd() {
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
	mountCmd.Flags().StringVar(&mountLocalUser, "local-user", "",
		"local user that owns the mounted files instead of the user running the mount; other users may then open them as their mode allows (a non-root mount needs user_allow_other in /etc/fuse.conf)")
	mountCmd.Flags().StringVar(&mountRemoteUser, "remote-user", "",
		"ask the remote to serve the files as this user; the remote allows it only if its pty.key_access lists that user for your key")
	mountCmd.Flags().BoolVar(&mountPersist, "persist", false, mountPersistUsage)
	RootCmd.AddCommand(mountCmd, umountCmd)
}

var mountCmd = &cobra.Command{
	Use:   "mount <pk>[@<host>:<port>] <mountpoint>",
	Short: "Mount a peer visor's filesystem over the sftp subsystem",
	Long: `mount requests the peer's dmsgpty sftp subsystem and exposes the
remote filesystem at <mountpoint> via FUSE. A name works in place of <pk>: a
contact (skywire cli contacts) or the hostname of a visor attached to your
hypervisor. Three transport modes,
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
  auto       via-visor, skynet first, then dmsg, as 'pty exec' does.
  dmsg       via-visor over dmsg. dmsg://<pk> selects it too.
  skynet     via-visor over a skynet route. skynet://<pk> selects it too.
  tcp        direct-TCP; a <pk>@host:port target (or tcp://<pk>@host:port)
             selects it automatically.
--standalone still forces the dmsg-standalone client path on a bare <pk>.
A target scheme that disagrees with an explicit --transport errors.

Runs in the foreground. Send SIGINT (Ctrl-C) or SIGTERM to unmount
and exit. With --persist the mount is saved in the visor config instead,
with its transport, and the visor process mounts it now and at every
start (auto, dmsg or skynet only). List or remove saved mounts with
'pty fs mounts'.`,
	Args:                  cobra.ExactArgs(2),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := mountAndroidRefuse(androidenv.AppSandboxed()); err != nil {
			return err
		}
		if mountRemoteUser != "" && !pty.RemoteUserNameValid(mountRemoteUser) {
			return fmt.Errorf("ptyfs: --remote-user %q is not a valid user name", mountRemoteUser)
		}
		mountpoint := args[1]
		target, err := clirpc.VisorTargetKeyed(cmd.Flags(), args[0])
		if err != nil {
			return err
		}
		eff, rest, err := mountTransportResolve(target, cmd.Flags().Changed("transport"))
		if err != nil {
			return err
		}

		if mountPersist {
			if mountStandalone || eff == internal.TransportTCP {
				return fmt.Errorf("ptyfs: --persist mounts through the visor; it takes no --standalone or tcp transport")
			}
			m, err := mountsEntry(rest, mountpoint, mountRemoteRoot, mountReadOnly, eff)
			if err != nil {
				return err
			}
			m.LocalUser = mountLocalUser
			m.RemoteUser = mountRemoteUser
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

		// --visor-key is canonical; --no-visor-key is the hidden opt-out
		// alias. --visor-key wins when both are set. Consulted only on
		// the direct-TCP path — the dmsg paths never borrow the visor key
		// (a second client on the visor's PK collides in dmsg discovery).
		useVisorKey := ptyfsVisorKey
		if !cmd.Flags().Changed("visor-key") && cmd.Flags().Changed("no-visor-key") {
			useVisorKey = !ptyfsNoVisor
		}

		switch eff {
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
			dial := func() (io.ReadWriteCloser, error) {
				return pty.DialSftpTCP(ctx, addr, myPK, mySK, rPK, mountRemoteUser)
			}
			return runMount(ctx, dial, rPK, mountpoint, fmt.Sprintf("%s@%s (tcp)", rPK, addr), mountFlagOptions())

		default:
			// via-visor (auto/dmsg/skynet) or dmsg-standalone (--standalone).
			if mountStandalone {
				if eff == internal.TransportSkynet {
					return fmt.Errorf("ptyfs: --standalone dials over dmsg; skynet goes through the local visor")
				}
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
				dial := func() (io.ReadWriteCloser, error) {
					return pty.DialSftpDmsg(ctx, dmsgC, rPK, skyenv.DmsgPtyPort, mountRemoteUser)
				}
				return runMount(ctx, dial, rPK, mountpoint, fmt.Sprintf("%s (dmsg-standalone)", rPK), mountFlagOptions())
			}

			// via-visor: the LOCAL visor opens the stream to the peer's
			// pty port (22) as itself, over dmsg or a skynet route. No CLI
			// key needs whitelisting and there's no discovery collision.
			rPK, err := parseBarePK(rest)
			if err != nil {
				return err
			}
			return runMount(ctx, bridgeSftpDial(eff, rPK, mountRemoteUser), rPK, mountpoint, fmt.Sprintf("%s (via-visor %s)", rPK, eff), mountFlagOptions())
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
		bin, err := fusermountPath()
		if err != nil {
			return fmt.Errorf("ptyfs umount %s: %w", args[0], err)
		}
		out, err := exec.Command(bin, "-u", args[0]).CombinedOutput() //nolint:gosec // fusermount from PATH, the arg is the mountpoint
		if err != nil {
			return fmt.Errorf("ptyfs umount %s: %w (%s)", args[0], err, string(out))
		}
		return nil
	},
}

// mountMaxWrite is the largest FUSE read or write the mount asks for, the
// kernel's default fs.fuse.max_pages_limit of 256 pages.
const mountMaxWrite = 1 << 20

// mountOptions are the per-mount settings runMount reads.
type mountOptions struct {
	remoteRoot        string
	readOnly, debug   bool
	attrTTL, entryTTL time.Duration
	localUser         string
}

// mountFlagOptions returns the mount command's flags as mountOptions.
func mountFlagOptions() mountOptions {
	return mountOptions{remoteRoot: mountRemoteRoot, readOnly: mountReadOnly, debug: mountDebug,
		attrTTL: mountAttrTTL, entryTTL: mountEntryTTL, localUser: mountLocalUser}
}

// mountOwnerLookup returns the uid and gid of a local user name or numeric uid.
func mountOwnerLookup(name string) (*fuse.Owner, error) {
	u, err := user.Lookup(name)
	if err != nil {
		if u, err = user.LookupId(name); err != nil {
			return nil, fmt.Errorf("ptyfs: local user %q: %w", name, err)
		}
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("ptyfs: local user %q uid: %w", name, err)
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("ptyfs: local user %q gid: %w", name, err)
	}
	return &fuse.Owner{Uid: uint32(uid), Gid: uint32(gid)}, nil
}

// MountRun mounts m for the visor (visor.Options.PtyFsMountRun). dial opens
// the visor's own stream to the peer's pty port.
func MountRun(ctx context.Context, m visorconfig.PtyFsMount, dial func() (net.Conn, error)) error {
	if err := mountAndroidRefuse(androidenv.AppSandboxed()); err != nil {
		return err
	}
	if err := mountStaleClear(m.Dir); err != nil {
		return err
	}
	_, statErr := os.Stat(m.Dir)
	if err := os.MkdirAll(m.Dir, 0o750); err != nil {
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("ptyfs: mountpoint %s exists but cannot be read (%v), so it is not a usable directory: %w", m.Dir, statErr, err)
		}
		return fmt.Errorf("ptyfs: mountpoint %s: %w", m.Dir, err)
	}
	if errors.Is(statErr, os.ErrNotExist) {
		// Removing a mount, or a retry wait, leaves no dir the visor made.
		defer os.Remove(m.Dir) //nolint:errcheck // only an empty dir goes; a filled one stays
	}
	sftpDial := func() (io.ReadWriteCloser, error) {
		conn, err := dial()
		if err != nil {
			return nil, err
		}
		rwc, err := pty.OpenSftpConnAs(conn, m.RemoteUser)
		if err != nil {
			_ = conn.Close() //nolint:errcheck,gosec
			return nil, err
		}
		if tn, ok := conn.(interface{ TransportName() string }); ok {
			ct := ptyfsdocuments.ConnTransport{ReadWriteCloser: rwc, Transport: tn.TransportName()}
			if tr, ok := conn.(interface{ TransportRouted() bool }); ok {
				ct.Routed = tr.TransportRouted()
			}
			rwc = ct
		}
		return rwc, nil
	}
	mo := mountOptions{remoteRoot: m.RemoteRoot, readOnly: m.ReadOnly, attrTTL: time.Second, entryTTL: time.Second, localUser: m.LocalUser}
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
	// Files are reported as the mounting user's, so access checks, which go-fuse
	// answers from the owner and mode (fs.rawBridge.Access), let that user in.
	sr.owner = &fuse.Owner{Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid())} //nolint:gosec // uid and gid are non-negative and fit uint32
	if mo.localUser != "" {
		owner, err := mountOwnerLookup(mo.localUser)
		if err != nil {
			return err
		}
		sr.owner = owner
	}
	if _, _, err := sr.session(); err != nil {
		return fmt.Errorf("ptyfs: sftp handshake: %w", err)
	}
	defer sr.close()
	sr.remoteRootFallback()

	root := &sftpNode{root: sr}

	opts := &fs.Options{
		AttrTimeout:  &mo.attrTTL,
		EntryTimeout: &mo.entryTTL,
	}
	opts.MountOptions.Debug = mo.debug
	// Larger FUSE writes carry more concurrent sftp chunks per round trip.
	// go-fuse lowers it to the kernel's fs.fuse.max_pages_limit.
	opts.MountOptions.MaxWrite = mountMaxWrite
	opts.MountOptions.Name = "skywire-ptyfs"
	opts.MountOptions.FsName = rPK.String()
	if mo.readOnly {
		opts.MountOptions.Options = append(opts.MountOptions.Options, "ro")
	}
	if sr.owner.Uid != uint32(os.Getuid()) { //nolint:gosec // uid is non-negative and fits uint32
		// The kernel checks each open against the mode and the owner below (fuse(8), default_permissions).
		opts.MountOptions.AllowOther = true
		opts.MountOptions.Options = append(opts.MountOptions.Options, "default_permissions")
	}

	server, err := fs.Mount(mountpoint, root, opts)
	if err != nil {
		return fmt.Errorf("ptyfs: FUSE mount %s: %w", mountpoint, err)
	}
	sr.mu.Lock()
	transport := sr.transport
	sr.mu.Unlock()
	cmdutil.Eprintf("ptyfs: mounted %s -> %s%s (remote-root=%s)\n", mountpoint, display, mountTransportSuffix(transport), root.root.remoteRoot) //nolint:errcheck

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
		// Busy, as when a file manager has it open. A lazy unmount frees the
		// path now and lets the open handles fail.
		cmdutil.Eprintf("ptyfs: unmount %s: %v; detaching it\n", mountpoint, strings.Join(strings.Fields(err.Error()), " ")) //nolint:errcheck
		if err := mountDetach(mountpoint); err != nil {
			cmdutil.Eprintf("ptyfs: detach %s: %v\n", mountpoint, err) //nolint:errcheck
		}
	}
	return nil
}

// mountStaleProbeWait bounds the stat of a mountpoint whose server may hang.
const mountStaleProbeWait = 2 * time.Second

// mountStaleClear lazily unmounts a mount left at dir by a server that is
// gone (ENOTCONN) or by a pty fs mount that no longer answers (EIO), so dir
// can be mounted again. A pty fs mount at dir that still answers is an error.
func mountStaleClear(dir string) error {
	statErr := mountStatProbe(dir)
	listed := mountInfoPtyfsListed(dir)
	switch {
	case errors.Is(statErr, syscall.ENOTCONN), errors.Is(statErr, syscall.ECONNABORTED):
	case listed && statErr != nil:
	case listed:
		return fmt.Errorf("ptyfs: %s is already a pty fs mount", dir)
	default:
		return nil
	}
	if err := mountDetach(dir); err != nil {
		return fmt.Errorf("ptyfs: stale mount at %s: %w", dir, err)
	}
	cmdutil.Eprintf("ptyfs: removed a stale mount at %s\n", dir) //nolint:errcheck
	return nil
}

// mountStatProbe stats dir, giving up after mountStaleProbeWait; the stat of
// a hung FUSE mount may never return, and its goroutine is then left behind.
func mountStatProbe(dir string) error {
	done := make(chan error, 1)
	go func() {
		_, err := os.Stat(dir)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(mountStaleProbeWait):
		return fmt.Errorf("stat %s: no answer in %s", dir, mountStaleProbeWait)
	}
}

// mountInfoPtyfsListed reports whether /proc/self/mountinfo lists a pty fs
// mount at dir.
func mountInfoPtyfsListed(dir string) bool {
	info, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	return mountInfoPtyfsAt(string(info), dir)
}

// mountInfoPtyfsAt reports whether the mountinfo text lists a
// fuse.skywire-ptyfs mount at dir (proc_pid_mountinfo(5)).
func mountInfoPtyfsAt(info, dir string) bool {
	for _, line := range strings.Split(info, "\n") {
		pre, post, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		fields, postFields := strings.Fields(pre), strings.Fields(post)
		if len(fields) < 5 || len(postFields) < 1 {
			continue
		}
		if postFields[0] == "fuse.skywire-ptyfs" && mountInfoUnescape(fields[4]) == dir {
			return true
		}
	}
	return false
}

// mountInfoUnescape undoes the octal escapes of space, tab, newline and
// backslash in a mountinfo path.
func mountInfoUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// fusermountPath finds fusermount3 or, on older systems, fusermount.
func fusermountPath() (string, error) {
	bin, err := exec.LookPath("fusermount3")
	if err != nil {
		bin, err = exec.LookPath("fusermount")
	}
	return bin, err
}

// mountDetach lazily unmounts dir (MNT_DETACH, umount(2)): the path is free at
// once and open files fail. As root by umount(2), else by fusermount -uz.
func mountDetach(dir string) error {
	if os.Geteuid() == 0 {
		return syscall.Unmount(dir, syscall.MNT_DETACH)
	}
	bin, err := fusermountPath()
	if err != nil {
		return err
	}
	out, err := exec.Command(bin, "-u", "-z", dir).CombinedOutput() //nolint:gosec // fusermount from PATH, the dir is the mountpoint
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(string(out)), err)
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

// sftpAnswerTimeout is how long a request may wait while the peer sends
// nothing at all. The session is then dropped and dialed again, so a peer
// that went silent gives an error rather than a file operation that never
// returns.
var sftpAnswerTimeout = 30 * time.Second

// sftpRoot is the per-mount state shared by every sftpNode in the tree: the
// sftp session, redialed when it drops, and the remote root node paths are
// rooted at.
type sftpRoot struct {
	dial       func() (io.ReadWriteCloser, error)
	remoteRoot string
	owner      *fuse.Owner // reported owner of every file, the mounting user by default

	mu        sync.Mutex
	cli       *sftp.Client
	received  *sftpConnReceived // counts what the current session reads
	gen       int               // bumped per session
	transport string            // the current session's transport, "" when unnamed
	closed    bool              // the mount ended; no more dials

	handlesMu sync.Mutex
	handles   map[*sftpHandle]struct{} // open file handles, for writesDrain
}

// errMountClosed fails requests on a mount that was unmounted while in use.
var errMountClosed = errors.New("ptyfs: the mount was removed")

// sftpConnReceived counts the reads that returned data, so a waiting
// request can tell a slow peer from a silent one.
type sftpConnReceived struct {
	io.ReadWriteCloser
	reads atomic.Uint64
}

func (c *sftpConnReceived) Read(p []byte) (int, error) {
	n, err := c.ReadWriteCloser.Read(p)
	if n > 0 {
		c.reads.Add(1)
	}
	return n, err
}

// session returns the live sftp client, dialing a new one if the last was lost.
func (r *sftpRoot) session() (*sftp.Client, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cli != nil {
		return r.cli, r.gen, nil
	}
	if r.closed {
		return nil, r.gen, errMountClosed
	}
	rwc, err := r.dial()
	if err != nil {
		return nil, r.gen, err
	}
	received := &sftpConnReceived{ReadWriteCloser: rwc}
	// NewClientPipe waits for the peer's version packet with no limit of its own.
	silent := time.AfterFunc(sftpAnswerTimeout, func() { _ = rwc.Close() }) //nolint:errcheck,gosec
	c, err := sftp.NewClientPipe(received, received, sftpClientOptions()...)
	if !silent.Stop() {
		if err == nil {
			_ = c.Close() //nolint:errcheck,gosec
		}
		err = fmt.Errorf("the peer did not start the sftp session in %s", sftpAnswerTimeout)
	}
	if err != nil {
		_ = rwc.Close() //nolint:errcheck,gosec
		return nil, r.gen, fmt.Errorf("sftp session with the peer: %w", err)
	}
	r.cli = c
	r.received = received
	r.transport = mountTransportShown(rwc)
	r.gen++
	if r.gen > 1 {
		cmdutil.Eprintf("ptyfs: reconnected to the peer%s\n", mountTransportSuffix(r.transport)) //nolint:errcheck
	}
	return c, r.gen, nil
}

// sftpClientOptions sends the chunks of one FUSE write at once, as the
// client already does for reads, so a write costs one round trip rather
// than one per 32 KiB packet. WriteAt still returns only when every chunk
// is acknowledged, and reports the first failed offset.
func sftpClientOptions() []sftp.ClientOption {
	return []sftp.ClientOption{sftp.UseConcurrentWrites(true)}
}

// mountTransportShown names the transport a session stream went over, ""
// when the dial did not say.
func mountTransportShown(rwc io.ReadWriteCloser) string {
	if tp, ok := rwc.(interface{ TransportPath() string }); ok {
		return tp.TransportPath()
	}
	tn, ok := rwc.(interface{ TransportName() string })
	if !ok || tn.TransportName() == "" {
		return ""
	}
	name := tn.TransportName()
	if name != visorconfig.PtyFsMountTransportSkynet {
		return name
	}
	if tr, ok := rwc.(interface{ TransportRouted() bool }); ok && tr.TransportRouted() {
		return name + " route"
	}
	return name + " direct"
}

// mountTransportSuffix is " over <transport>" for a named transport.
func mountTransportSuffix(transport string) string {
	if transport == "" {
		return ""
	}
	return " over " + transport
}

// silenceWatch drops session gen when the peer sends nothing for
// sftpAnswerTimeout, which fails the requests waiting on it. The caller runs
// the returned stop when its request is done.
func (r *sftpRoot) silenceWatch(gen int) (stop func()) {
	r.mu.Lock()
	received, current := r.received, r.gen
	r.mu.Unlock()
	if received == nil || current != gen {
		return func() {}
	}
	wait := sftpAnswerTimeout
	done := make(chan struct{})
	go func() {
		t := time.NewTimer(wait)
		defer t.Stop()
		last := received.reads.Load()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				n := received.reads.Load()
				if n == last {
					cmdutil.Eprintf("ptyfs: the peer sent nothing for %s, reconnecting\n", wait) //nolint:errcheck
					r.lost(gen)
					return
				}
				last = n
				t.Reset(wait)
			}
		}
	}()
	return func() { close(done) }
}

// remoteRootAndroidShared is the shared storage of an Android peer, the
// folder its Files app shows.
const remoteRootAndroidShared = "/storage/emulated/0"

// remoteRootFallback moves a mount of "/" when the peer may not list "/", as
// an Android app may not: to the peer's shared storage, else, when the app
// may not read that either, to the peer's working folder, the app's own files.
func (r *sftpRoot) remoteRootFallback() {
	if r.remoteRoot != "/" {
		return
	}
	if _, err := r.readDir("/"); err == nil || !errors.Is(err, os.ErrPermission) {
		return
	}
	_, err := r.readDir(remoteRootAndroidShared)
	if err == nil {
		r.remoteRoot = remoteRootAndroidShared
		cmdutil.Eprintf("ptyfs: the peer may not list /; mounting its shared storage %s instead\n", remoteRootAndroidShared) //nolint:errcheck
		return
	}
	sharedErr := err
	var wd string
	err = r.do(func(c *sftp.Client) error { wd, err = c.Getwd(); return err })
	if err == nil && wd != "/" && wd != "" {
		if _, err = r.readDir(wd); err == nil {
			r.remoteRoot = wd
			cmdutil.Eprintf("ptyfs: the peer may not list / or its shared storage %s (%v); mounting its working folder %s instead\n", remoteRootAndroidShared, sharedErr, wd) //nolint:errcheck
			return
		}
	}
	cmdutil.Eprintln("ptyfs: the peer may not list /; mount a folder it allows with --remote-root") //nolint:errcheck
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
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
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

// doChange is do for a change that a lost connection can make run twice. A second
// run that fails is a success when done shows that the first one had worked.
func (r *sftpRoot) doChange(change func(c *sftp.Client) error, done func(c *sftp.Client, err error) bool) error {
	runs := 0
	return r.do(func(c *sftp.Client) error {
		runs++
		err := change(c)
		if err != nil && runs > 1 && !sessionGone(err) && done(c, err) {
			return nil
		}
		return err
	})
}

// sftpGone is the done of a removal.
func sftpGone(_ *sftp.Client, err error) bool { return errors.Is(err, os.ErrNotExist) }

func (r *sftpRoot) mkdir(p string) error {
	return r.doChange(func(c *sftp.Client) error { return c.Mkdir(p) }, func(c *sftp.Client, _ error) bool {
		fi, err := c.Lstat(p)
		return err == nil && fi.IsDir()
	})
}

// rename moves from to to, replacing it, and the paths of the open handles with it.
func (r *sftpRoot) rename(from, to string) error {
	r.writesDrain(from)
	err := r.doChange(func(c *sftp.Client) error {
		// The plain sftp rename need not replace an existing file.
		if err := c.PosixRename(from, to); err == nil || sessionGone(err) || errors.Is(err, os.ErrNotExist) {
			return err
		}
		return c.Rename(from, to)
	}, func(c *sftp.Client, err error) bool {
		_, statErr := c.Lstat(to)
		return errors.Is(err, os.ErrNotExist) && statErr == nil
	})
	if err == nil {
		r.handlesRenamed(from, to)
	}
	return err
}

// doGen is do, also telling fn which session it runs on.
func (r *sftpRoot) doGen(fn func(c *sftp.Client, gen int) error) error {
	for attempt := 0; ; attempt++ {
		c, gen, err := r.session()
		if err != nil {
			return err
		}
		stop := r.silenceWatch(gen)
		err = fn(c, gen)
		stop()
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
	h.ra = readahead.New(h.readDirect)
	h.wb = writebehind.New(h.writeDirect)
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
	r.handleOpened(h)
	return h, nil
}

// sftpNode is one inode in the FUSE tree. Its remote path comes from the
// inode tree on every call, so a rename moves it and all its descendants.
type sftpNode struct {
	fs.Inode
	root *sftpRoot
}

// remotePath returns the absolute remote path this inode refers to.
func (n *sftpNode) remotePath() string {
	return path.Join(n.root.remoteRoot, n.Path(nil))
}

// childRelPath is the path of child name relative to the mount's remoteRoot.
func (n *sftpNode) childRelPath(name string) string {
	return path.Join(n.Path(nil), name)
}

// attrFill copies fi into a, with the mount's owner when it has one.
func (r *sftpRoot) attrFill(fi os.FileInfo, a *fuse.Attr) {
	fillAttrFromFileInfo(fi, a)
	// st_blksize: cp and other copiers size their buffer from it, so each
	// write fills one FUSE write instead of a quarter of it.
	a.Blksize = mountMaxWrite
	if r.owner != nil {
		a.Owner = *r.owner
	}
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
	// sftp v3 carries no link count. 0 reads as a deleted file; 1 is what sshfs reports.
	a.Nlink = 1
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
	_ fs.NodeStatfser   = (*sftpNode)(nil)
)

// statfsNameMax is NAME_MAX on Linux, reported when the remote cannot say.
const statfsNameMax = 255

// Statfs reports the remote filesystem's statvfs. Without it go-fuse leaves
// every field zero, and file managers then reject any new name as too long.
func (n *sftpNode) Statfs(_ context.Context, out *fuse.StatfsOut) syscall.Errno {
	out.NameLen = statfsNameMax
	out.Bsize = 4096
	out.Frsize = 4096
	var st *sftp.StatVFS
	if err := n.root.do(func(c *sftp.Client) (err error) {
		st, err = c.StatVFS(n.remotePath())
		return err
	}); err != nil || st == nil {
		return 0
	}
	out.Blocks, out.Bfree, out.Bavail = st.Blocks, st.Bfree, st.Bavail
	out.Files, out.Ffree = st.Files, st.Ffree
	if st.Frsize > 0 && st.Frsize <= math.MaxUint32 {
		out.Frsize = uint32(st.Frsize) //nolint:gosec // bounded above
	}
	if st.Bsize > 0 && st.Bsize <= math.MaxUint32 {
		out.Bsize = uint32(st.Bsize) //nolint:gosec // bounded above
	}
	if st.Namemax > 0 && st.Namemax <= math.MaxUint32 {
		out.NameLen = uint32(st.Namemax) //nolint:gosec // bounded above
	}
	return 0
}

func (n *sftpNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	rel := n.childRelPath(name)
	abs := path.Join(n.root.remoteRoot, rel)
	n.root.writesDrain(abs)
	fi, err := n.root.lstat(abs)
	if err != nil {
		return nil, sftpToErrno(err)
	}
	n.root.attrFill(fi, &out.Attr)
	child := &sftpNode{root: n.root}
	stable := fs.StableAttr{Mode: out.Attr.Mode & syscall.S_IFMT}
	return n.NewInode(ctx, child, stable), 0
}

func (n *sftpNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	n.root.writesDrain(n.remotePath())
	fi, err := n.root.lstat(n.remotePath())
	if err != nil {
		return sftpToErrno(err)
	}
	n.root.attrFill(fi, &out.Attr)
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
	n.root.attrFill(fi, &out.Attr)
	child := &sftpNode{root: n.root}
	stable := fs.StableAttr{Mode: out.Attr.Mode & syscall.S_IFMT}
	return n.NewInode(ctx, child, stable), h, 0, 0
}

func (n *sftpNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	rel := n.childRelPath(name)
	abs := path.Join(n.root.remoteRoot, rel)
	if err := n.root.mkdir(abs); err != nil {
		return nil, sftpToErrno(err)
	}
	if mode != 0 {
		_ = n.root.do(func(c *sftp.Client) error { return c.Chmod(abs, os.FileMode(mode&0o7777)) }) //nolint:errcheck,gosec
	}
	fi, err := n.root.lstat(abs)
	if err != nil {
		return nil, sftpToErrno(err)
	}
	n.root.attrFill(fi, &out.Attr)
	child := &sftpNode{root: n.root}
	stable := fs.StableAttr{Mode: out.Attr.Mode & syscall.S_IFMT}
	return n.NewInode(ctx, child, stable), 0
}

func (n *sftpNode) Unlink(_ context.Context, name string) syscall.Errno {
	if err := n.root.doChange(func(c *sftp.Client) error { return c.Remove(path.Join(n.remotePath(), name)) }, sftpGone); err != nil {
		return sftpToErrno(err)
	}
	return 0
}

func (n *sftpNode) Rmdir(_ context.Context, name string) syscall.Errno {
	if err := n.root.doChange(func(c *sftp.Client) error { return c.RemoveDirectory(path.Join(n.remotePath(), name)) }, sftpGone); err != nil {
		return sftpToErrno(err)
	}
	return 0
}

// renameNoReplace is RENAME_NOREPLACE of renameat2(2).
const renameNoReplace = 1

func (n *sftpNode) Rename(_ context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if flags&^renameNoReplace != 0 {
		return syscall.EINVAL
	}
	np, ok := newParent.(*sftpNode)
	if !ok {
		return syscall.EXDEV
	}
	oldAbs := path.Join(n.remotePath(), name)
	newAbs := path.Join(np.remotePath(), newName)
	if flags&renameNoReplace != 0 {
		if _, err := n.root.lstat(newAbs); err == nil {
			return syscall.EEXIST
		}
	}
	if err := n.root.rename(oldAbs, newAbs); err != nil {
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

func (n *sftpNode) Setattr(_ context.Context, fh fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	abs := n.remotePath()
	if h, ok := fh.(*sftpHandle); ok {
		_ = h.wb.Flush() //nolint:errcheck // returned by the handle's own Flush
	}
	n.root.writesDrain(abs)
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
	n.root.attrFill(fi, &out.Attr)
	return 0
}

// sftpHandle is the FileHandle backing one Open/Create. When the session it
// was opened on is lost, it reopens the file on the new one: FUSE reads and
// writes carry their own offsets, so nothing else needs restoring.
type sftpHandle struct {
	root  *sftpRoot
	path  string // guarded by root.handlesMu, a rename changes it
	flags int

	mu  sync.Mutex
	f   *sftp.File
	gen int

	ra *readahead.Reader
	wb *writebehind.Writer
}

var (
	_ fs.FileReader   = (*sftpHandle)(nil)
	_ fs.FileWriter   = (*sftpHandle)(nil)
	_ fs.FileReleaser = (*sftpHandle)(nil)
	_ fs.FileFlusher  = (*sftpHandle)(nil)
	_ fs.FileFsyncer  = (*sftpHandle)(nil)
)

// Fsync waits for the writes in flight, then asks the peer to sync the file
// when it offers fsync@openssh.com. A peer without it reports success, as sshfs does.
func (h *sftpHandle) Fsync(_ context.Context, _ uint32) syscall.Errno {
	if err := h.wb.Flush(); err != nil {
		return sftpToErrno(err)
	}
	err := h.with(func(f *sftp.File) error { return f.Sync() })
	var status *sftp.StatusError
	if errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxOpUnsupported {
		return 0
	}
	return sftpToErrno(err)
}

// with runs fn on the file, reopening it on a new session if needed.
func (h *sftpHandle) with(fn func(f *sftp.File) error) error {
	return h.root.doGen(func(c *sftp.Client, gen int) error {
		h.mu.Lock()
		if h.gen != gen {
			// Already created and maybe written: reopen it as it is.
			f, err := c.OpenFile(h.root.handlePath(h), h.flags&^(os.O_CREATE|os.O_EXCL|os.O_TRUNC))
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
		if f == nil {
			return os.ErrClosed
		}
		return fn(f)
	})
}

func (h *sftpHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if err := h.wb.Flush(); err != nil {
		return nil, sftpToErrno(err)
	}
	n, err := h.ra.ReadAt(ctx, dest, off)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if ctx.Err() != nil {
		return nil, syscall.EINTR
	}
	if err != nil {
		return nil, sftpToErrno(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

// Write hands data to the write behind window and returns before the peer
// has it. A failed write is returned by a later Write, Flush, Fsync or Release.
func (h *sftpHandle) Write(_ context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	h.ra.Drop()
	n, err := h.wb.WriteAt(data, off)
	if err != nil {
		return 0, sftpToErrno(err)
	}
	return uint32(n), 0 //nolint:gosec // n is len(data), which FUSE bounds by max_write (mountMaxWrite)
}

// Release waits for the writes in flight and closes the file, returning the
// first error of either.
func (h *sftpHandle) Release(_ context.Context) syscall.Errno {
	h.ra.Drop()
	werr := h.wb.Flush()
	h.root.handleReleased(h)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.f == nil {
		return sftpToErrno(werr)
	}
	stop := h.root.silenceWatch(h.gen)
	err := h.f.Close()
	stop()
	h.f = nil
	if werr != nil {
		return sftpToErrno(werr)
	}
	if err != nil && !sessionGone(err) {
		return sftpToErrno(err)
	}
	return 0
}

// Flush runs on every close of a file descriptor. It waits for the writes in
// flight, so close returns their first error.
func (h *sftpHandle) Flush(_ context.Context) syscall.Errno {
	return sftpToErrno(h.wb.Flush())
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

// MountClear lazily unmounts a pty fs mount still listed at dir after the
// visor stopped its server (visor.Options.PtyFsMountClear). Any other mount
// at dir is left alone.
func MountClear(dir string) error {
	return mountClearFrom(dir, mountInfoPtyfsListed, mountDetach)
}

// mountClearFrom detaches dir when listed says a pty fs mount is there.
func mountClearFrom(dir string, listed func(string) bool, detach func(string) error) error {
	if !listed(dir) {
		return nil
	}
	if err := detach(dir); err != nil {
		return fmt.Errorf("ptyfs: unmount %s: %w", dir, err)
	}
	return nil
}

// mountAndroidRefuse is the error for a mount in an Android app such as
// Termux, which may not mount and cannot add a location to the Files app.
func mountAndroidRefuse(sandboxed bool) error {
	if !sandboxed {
		return nil
	}
	return errors.New("ptyfs: Android does not let Termux mount a filesystem without root; use the Skywire Android app, which shows mounts in the Files app, or copy single files with 'skywire cli dmsg scp'")
}
