//go:build android

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_android.go c4-vis-cli
//
// An Android app cannot mount with FUSE. Here a mount is a root of the
// app's document provider instead, which the Files app and the system
// document picker show as a storage location. Documents serves them; the
// app's platform bridge answers the system's calls from it.
package cliptyfs

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"sync"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Documents serves every mount of this process as a document provider root.
var Documents = ptyfsdocuments.NewProvider()

var (
	mountReadOnly   bool
	mountRemoteRoot string
)

// mountsRunning holds the cancel of each mount the mount command serves in
// this process, by dir, for umount.
var mountsRunning struct {
	mu     sync.Mutex
	cancel map[string]context.CancelFunc
}

// mountCommandsAdd registers mount and umount on RootCmd. The init in
// ptyfs.go calls it.
func mountCommandsAdd() {
	mountCmd.Flags().BoolVar(&mountReadOnly, "ro", false, "serve read-only")
	mountCmd.Flags().StringVar(&mountRemoteRoot, "remote-root", "/", "absolute path on the remote to expose as the root")
	mountCmd.Flags().BoolVar(&mountPersist, "persist", false, mountPersistUsage)
	RootCmd.AddCommand(mountCmd, umountCmd)
}

var mountCmd = &cobra.Command{
	Use:   "mount <pk> <dir>",
	Short: "Show a peer visor's filesystem in the Files app",
	Long: `On Android there is no FUSE. mount shows the peer's filesystem in the
Files app and the system document picker as a storage location named after
<dir>, until 'pty fs umount <dir>' or Ctrl-C. <dir> only names it.

With --persist the mount is saved in the visor config instead, and the visor
serves it now and at every start. List or remove saved mounts with
'pty fs mounts'.`,
	Args:         cobra.ExactArgs(2),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		target, err := clirpc.VisorTargetKeyed(cmd.Flags(), args[0])
		if err != nil {
			return err
		}
		eff, rest, err := mountTransportResolve(target, cmd.Flags().Changed("transport"))
		if err != nil {
			return err
		}
		if eff == internal.TransportTCP {
			return fmt.Errorf("ptyfs: on Android a mount goes through the visor; use --transport auto, dmsg or skynet")
		}
		if mountPersist {
			m, err := mountsEntry(rest, args[1], mountRemoteRoot, mountReadOnly, eff)
			if err != nil {
				return err
			}
			return mountsSave(cmd, m)
		}
		var rPK cipher.PubKey
		if err := rPK.Set(rest); err != nil {
			return fmt.Errorf("ptyfs: %q is not a public key: %w", rest, err)
		}
		dir, err := filepath.Abs(args[1])
		if err != nil {
			return err
		}
		dial := bridgeSftpDial(eff, rPK, "")
		rwc, err := dial()
		if err != nil {
			return err
		}
		_ = rwc.Close() //nolint:errcheck

		ctx, cancel := cmdutil.SignalContext(cmd.Context(), nil)
		defer cancel()
		mountsRunning.mu.Lock()
		if mountsRunning.cancel == nil {
			mountsRunning.cancel = map[string]context.CancelFunc{}
		}
		mountsRunning.cancel[dir] = cancel
		mountsRunning.mu.Unlock()
		defer func() {
			mountsRunning.mu.Lock()
			delete(mountsRunning.cancel, dir)
			mountsRunning.mu.Unlock()
		}()
		m := visorconfig.PtyFsMount{PK: rPK, Dir: dir, RemoteRoot: mountRemoteRoot, ReadOnly: mountReadOnly, Transport: eff}
		fmt.Fprintf(cmd.OutOrStdout(), "ptyfs: %s -> %s (remote-root=%s, transport=%s) is in the Files app\n", dir, rPK, mountRemoteRootOf(m), eff) //nolint:errcheck
		return Documents.RootRun(ctx, m, dial)
	},
}

var umountCmd = &cobra.Command{
	Use:          "umount <dir>",
	Short:        "Stop showing a pty fs mount started by mount",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(_ *cobra.Command, args []string) error {
		dir, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}
		mountsRunning.mu.Lock()
		cancel := mountsRunning.cancel[dir]
		mountsRunning.mu.Unlock()
		if cancel == nil {
			return fmt.Errorf("ptyfs: nothing mounted at %s by mount; remove a saved one with 'pty fs mounts rm %s'", dir, dir)
		}
		cancel()
		return nil
	},
}

// MountRun serves m as a document provider root for the visor
// (visor.Options.PtyFsMountRun). dial opens the visor's own stream to the
// peer's pty port.
func MountRun(ctx context.Context, m visorconfig.PtyFsMount, dial func() (net.Conn, error)) error {
	sftpDial := func() (io.ReadWriteCloser, error) {
		conn, err := dial()
		if err != nil {
			return nil, err
		}
		rwc, err := pty.OpenSftpConnAs(conn, m.RemoteUser)
		if err != nil {
			_ = conn.Close() //nolint:errcheck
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
	return Documents.RootRun(ctx, m, sftpDial)
}

// MountClear does nothing in this build (visor.Options.PtyFsMountClear).
func MountClear(string) error { return nil }
