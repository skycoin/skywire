// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mounts.go c4-vis-cli
//
// The saved mounts in pty_fs_mounts, which the visor mounts at start and
// keeps mounted. `mount --persist` adds one and `mounts` lists or removes them.
package cliptyfs

import (
	"fmt"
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

// mountPersist is --persist on mount: save the entry instead of mounting here.
var mountPersist bool

const mountPersistUsage = "save the mount in the visor config; the visor mounts it now and at every start"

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

// mountsSave adds m to the visor's pty_fs_mounts, replacing one at the same dir.
func mountsSave(cmd *cobra.Command, m visorconfig.PtyFsMount) error {
	c, err := clirpc.Client(cmd.Flags())
	if err != nil {
		return err
	}
	mounts, err := visorapi.PtyFsMountsRead(c)
	if err != nil {
		return fmt.Errorf("ptyfs: %w", err)
	}
	if err := visorapi.PtyFsMountsWrite(c, visorapi.PtyFsMountsUpsert(mounts, m)); err != nil {
		return fmt.Errorf("ptyfs: %w", err)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "ptyfs: saved %s -> %s (remote-root=%s); the visor mounts it now and at every start\n", m.Dir, m.PK, mountRemoteRootOf(m))
	return err
}

// mountsEntry builds a saved mount from the mount command's arguments.
func mountsEntry(pkArg, dirArg, remoteRoot string, readOnly bool) (visorconfig.PtyFsMount, error) {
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
	return visorconfig.PtyFsMount{PK: pk, Dir: dir, RemoteRoot: remoteRoot, ReadOnly: readOnly}, nil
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
	fmt.Fprintln(w, "DIR\tPK\tREMOTE ROOT\tMODE") //nolint:errcheck
	for _, m := range mounts {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", m.Dir, m.PK.Hex(), mountRemoteRootOf(m), mode) //nolint:errcheck
	}
	w.Flush() //nolint:errcheck,gosec
	return b.String()
}
