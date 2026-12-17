// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mounts.go c4-vis-cli
//
// The saved mounts in pty_fs_mounts, which the visor mounts at start and
// keeps mounted. `mount --persist` adds one and `mounts` lists or removes them.
package cliptyfs

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var mountsCmd = &cobra.Command{
	Use:   "mounts [ls|rm <dir>]",
	Short: "List or remove the mounts the visor keeps mounted",
	Long: `mounts lists pty_fs_mounts, the peer filesystems the visor mounts at
start and keeps mounted. 'pty fs mount --persist' adds one. rm removes the
one at <dir> and the visor unmounts it.

Examples:
  skywire cli pty fs mount --persist <pk> ~/mnt/peer --remote-root /srv
  skywire cli pty fs mounts
  skywire cli pty fs mounts rm ~/mnt/peer`,
	Args:                  cobra.MaximumNArgs(2),
	DisableFlagsInUseLine: true,
	SilenceUsage:          true,
	RunE: func(cmd *cobra.Command, args []string) error {
		op, dir, err := mountsArgsParse(args)
		if err != nil {
			return err
		}
		c, err := clirpc.Client(cmd.Flags())
		if err != nil {
			return err
		}
		mounts, err := visorapi.PtyFsMountsRead(c)
		if err != nil {
			return fmt.Errorf("ptyfs: %w", err)
		}
		if op == "rm" {
			if mounts, err = visorapi.PtyFsMountsRemove(mounts, dir); err != nil {
				return fmt.Errorf("ptyfs: %w", err)
			}
			if err := visorapi.PtyFsMountsWrite(c, mounts); err != nil {
				return fmt.Errorf("ptyfs: %w", err)
			}
		}
		internal.PrintOutput(cmd.Flags(), mounts, mountsRender(mounts))
		return nil
	},
}

// mountsArgsParse splits the arguments into an op and, for rm, an absolute dir.
func mountsArgsParse(args []string) (string, string, error) {
	if len(args) == 0 {
		return "ls", "", nil
	}
	switch args[0] {
	case "ls":
		if len(args) > 1 {
			return "", "", fmt.Errorf("ls takes no arguments")
		}
		return "ls", "", nil
	case "rm":
		if len(args) != 2 {
			return "", "", fmt.Errorf("rm needs the mount's directory")
		}
		dir, err := filepath.Abs(args[1])
		return "rm", dir, err
	}
	return "", "", fmt.Errorf("unknown action %q: want ls or rm", args[0])
}

// mountsEntry builds a saved mount from the mount command's arguments.
// transport is auto, dmsg or skynet; auto is saved as empty.
func mountsEntry(pkArg, dirArg, remoteRoot string, readOnly bool, transport string) (visorconfig.PtyFsMount, error) {
	var pk cipher.PubKey
	if err := pk.Set(strings.TrimSpace(pkArg)); err != nil {
		return visorconfig.PtyFsMount{}, fmt.Errorf("ptyfs: --persist needs a bare public key target: %w", err)
	}
	dir, err := filepath.Abs(dirArg)
	if err != nil {
		return visorconfig.PtyFsMount{}, err
	}
	if remoteRoot == "/" {
		remoteRoot = ""
	}
	if transport == visorconfig.PtyFsMountTransportAuto {
		transport = ""
	}
	return visorconfig.PtyFsMount{PK: pk, Dir: dir, RemoteRoot: remoteRoot, ReadOnly: readOnly, Transport: transport}, nil
}

func mountRemoteRootOf(m visorconfig.PtyFsMount) string {
	if m.RemoteRoot == "" {
		return "/"
	}
	return m.RemoteRoot
}

func mountsRender(mounts []visorconfig.PtyFsMount) string {
	if len(mounts) == 0 {
		return "no saved mounts; add one with 'pty fs mount --persist <pk> <dir>'\n"
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "DIR\tPK\tREMOTE ROOT\tMODE\tTRANSPORT") //nolint:errcheck
	for _, m := range mounts {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", m.Dir, m.PK.Hex(), mountRemoteRootOf(m), mode, mountTransportOf(m)) //nolint:errcheck
	}
	w.Flush() //nolint:errcheck,gosec
	return b.String()
}

func mountTransportOf(m visorconfig.PtyFsMount) string {
	if m.Transport == "" {
		return visorconfig.PtyFsMountTransportAuto
	}
	return m.Transport
}

// mountUserCurrent is the user who ran the command, or the user behind sudo.
// A root run has none, since root owning the mount is already the default.
func mountUserCurrent() string {
	if u, err := user.Current(); err == nil && u.Uid != "0" {
		return u.Username
	}
	if name := os.Getenv("SUDO_USER"); name != "root" {
		return name
	}
	return ""
}

// mountsLocalUserFill sets local_user to current when the entry has none, so
// every transport form saves the same owner for the visor's mount.
func mountsLocalUserFill(m visorconfig.PtyFsMount, current string) visorconfig.PtyFsMount {
	if m.LocalUser == "" {
		m.LocalUser = current
	}
	return m
}
