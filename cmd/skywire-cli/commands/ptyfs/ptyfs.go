// Package cliptyfs cmd/skywire-cli/commands/ptyfs/ptyfs.go c4-vis-cli
//
// `skywire cli pty fs` mounts a peer's filesystem, using sftp over the noise-XK pty
// connection. Linux mounts it with FUSE, Windows and macOS as a WebDAV drive.
package cliptyfs

import (
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Shared flags live in this all-platforms file because init registers them on every OS.
var (
	ptyfsSK        cipher.SecKey
	ptyfsNoVisor   bool
	ptyfsDefPort   string
	ptyfsTransport string
	ptyfsVisorKey  bool
)

// RootCmd is `skywire cli pty fs`. Subcommands are registered per platform, stubs off Linux.
var RootCmd = &cobra.Command{
	Use:   "fs",
	Short: "Mount a peer visor's filesystem over the pty subsystem (sftp)",
	Long: `skywire cli pty fs — mount a peer visor's filesystem over the skywire
pty subsystem's sftp channel. Like the sshfs tool, but the transport
is a noise-XK connection keyed to public keys (no SSH).

Same trust model as 'skywire cli pty shell':

  host-key check  -> noise XK pins the server PK from the
                     destination URL
  authorized keys -> dmsgpty whitelist on the server side
  client auth     -> client PK alone, derived from the local visor's
                     SK by default (override with --sk or
                     --visor-key=false)

On Linux mount needs FUSE, and the user must be allowed to mount with it
(typically by group membership or a passwordless fusermount). Windows and
macOS mount the files as a network drive and need no driver. webdav serves
them to any program that opens a WebDAV address, on every system.

Examples:
  # Mount a peer's root over its direct-TCP pty-host endpoint
  skywire cli pty fs mount 0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c@1.2.3.4:2022 ~/mnt/peer

  # Unmount
  skywire cli pty fs umount ~/mnt/peer

  # On Windows
  skywire cli pty fs mount <pk> X:`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
}

func init() {
	RootCmd.PersistentFlags().SortFlags = false
	RootCmd.PersistentFlags().VarP(&ptyfsSK, "sk", "s",
		"local client SK for the noise handshake (random if unset; pin for stable whitelist authorization)")
	RootCmd.PersistentFlags().BoolVar(&ptyfsNoVisor, "no-visor-key", false,
		"don't borrow the local visor's SK from "+visorconfig.SkywireConfig()+" — use --sk or a random one instead")
	RootCmd.PersistentFlags().StringVarP(&ptyfsDefPort, "port", "p", "2022",
		"default port when the destination omits one (e.g. '<pk>@host' resolves to <pk>@host:<port>)")
	RootCmd.PersistentFlags().StringVar(&ptyfsTransport, "transport", internal.TransportAuto,
		"transport: auto (via-visor, skynet then dmsg) | dmsg | skynet (via-visor) | tcp (direct, needs a <pk>@host:port target); --standalone forces standalone-dmsg")
	RootCmd.PersistentFlags().BoolVar(&ptyfsVisorKey, "visor-key", true,
		"borrow the local visor's SK from "+visorconfig.SkywireConfig()+" for the tcp noise handshake (default true; --sk wins)")
	_ = RootCmd.PersistentFlags().MarkHidden("no-visor-key") //nolint:errcheck
	RootCmd.AddCommand(mountsCmd)
	mountsEditFlagsAdd()
	mountCommandsAdd()
}
