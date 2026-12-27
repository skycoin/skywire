// Package cliskychat cmd/skywire-cli/commands/skychat/chat.go c4-vis-cli
//
// Interactive split-pane chat with the local skychat app over HTTP and /sse. --to fixes the
// recipient, while messages from others still show.
package cliskychat

import (
	"fmt"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
)

var chatCmd = &cobra.Command{
	Use:   "chat",
	Short: "Interactive chat TUI (split pane)",
	Long: `Interactive chat against the local skychat app.

Without --to: launches the unified TUI — a conversation picker that
lists known 1:1 peers (from chat history) and joined groups. Pick
an entry with ↑/↓ + Enter; Esc returns to the picker. From the
picker you can also press N (new DM), J (join group via invite), G
(create group), R (refresh).

With --to <pk-or-alias>: short-circuits straight into a 1:1 chat
view for that recipient. Same view shape as the picker path but
the conversation list is hidden.

Top pane scrolls message history; bottom pane is the compose line.
Enter sends. Esc or Ctrl+C quits/back. ↑/↓ or PgUp/PgDn scroll
history. Ctrl+N cycles outgoing network (skynet/dmsg) for 1:1
sends.

Requires the skychat app to be running (default --addr 127.0.0.1:8001).`,
	Run: func(cmd *cobra.Command, _ []string) {
		// An empty recipient opens the picker. Check others now, before the TUI takes the terminal.
		if err := validateNetwork(sendNet); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if recipient == "" {
			if err := runUnifiedTUI(httpAddr, sendNet); err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			return
		}
		pk, err := resolveTarget(recipient)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--to: %w", err))
		}
		if err := runChatTUI(httpAddr, pk.String(), sendNet); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
	},
}
