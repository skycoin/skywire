// Package clipty cmd/skywire-cli/commands/pty/root.go c4-vis-cli
// the unified namespace for the skywire pty subsystem: a remote shell and a
// remote-filesystem mount, plus the host (server) side, all keyed by public
// key over a noise-XK connection (no SSH involved).
//
//	pty host          — serve the pty subsystem on a TCP port (was `cli sshd`)
//	pty shell         — open a remote shell to a peer          (was `cli ssh`)
//	pty fs            — mount a peer's filesystem               (was `cli sshfs`)
//	pty exec/start    — one-shot / interactive shell over the dmsg overlay
//	pty list/ui/url   — list peers, open the dmsgpty UI         (was `cli dmsg pty …`)
//
// The exec/start/list/ui/url commands were re-parented here from `cli dmsg pty`
// (their RunE closures still live in the dmsg package; only the parent moved).
package clipty

import (
	"github.com/spf13/cobra"

	clidmsg "github.com/skycoin/skywire/cmd/skywire-cli/commands/dmsg"
	cliptyfs "github.com/skycoin/skywire/cmd/skywire-cli/commands/ptyfs"
	clirsync "github.com/skycoin/skywire/cmd/skywire-cli/commands/rsync"
	clissh "github.com/skycoin/skywire/cmd/skywire-cli/commands/ssh"
	clisshd "github.com/skycoin/skywire/cmd/skywire-cli/commands/sshd"
)

// RootCmd is `skywire cli pty`.
var RootCmd = &cobra.Command{
	Use:   "pty",
	Short: "Remote shell & filesystem over the skywire pty subsystem (key-addressed, noise-XK)",
	Long: `skywire cli pty — remote shell, remote command exec, and remote-
filesystem access over the skywire pty subsystem. Every form is keyed by
public key over a noise-XK connection; there is no SSH involved (the names
parallel ssh/sshd/sshfs only by analogy).

  pty exec   run a one-shot command on a peer visor (no TTY; scriptable)
  pty start  open an interactive shell to a peer over the dmsg overlay
  pty shell  open an interactive shell / one-shot exec over direct-TCP
  pty fs     mount a peer's filesystem (sftp + FUSE)
  pty host   serve the pty subsystem on a TCP port (peers connect by PK)
  pty list   list the visors currently connected over dmsg
  pty ui     open the dmsgpty web UI in a browser
  pty url    print the dmsgpty web UI URL
  pty whitelist  list or change the keys allowed to use this visor's pty

Transport vocabulary (shared with 'cli scp'): --transport
auto|dmsg|skynet|tcp, with per-command support (see each subcommand's
--help for its own matrix). 'auto' preserves each command's historical
default. Scheme-prefixed targets — dmsg://<pk>, skynet://<pk>,
tcp://<pk>@host:port — select the transport inline.`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
}

func init() {
	// Re-parent the previously top-level ssh/sshd/sshfs commands as pty
	// subcommands, renamed away from the OpenSSH-shaped names.
	clisshd.RootCmd.Use = "host"
	clissh.RootCmd.Use = "shell <pk>@<host>[:<port>] [-- <command> [args...]]"
	cliptyfs.RootCmd.Use = "fs"
	sftpServerSetup()
	clirsync.ServerSetup()

	RootCmd.AddCommand(
		clisshd.RootCmd,
		clissh.RootCmd,
		cliptyfs.RootCmd,
		whitelistCmd,
		sftpServerCmd,
		clirsync.ServerCmd,
	)

	// Fold the dmsg-overlay pty commands (exec/start/list/ui/url) in too:
	// re-parent PtyCmd's children from `cli dmsg pty` onto `cli pty`. Copy
	// the slice first since AddCommand mutates the source's child list.
	for _, sub := range append([]*cobra.Command{}, clidmsg.PtyCmd.Commands()...) {
		RootCmd.AddCommand(sub)
	}
}
