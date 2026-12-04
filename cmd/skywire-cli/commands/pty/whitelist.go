// Package clipty cmd/skywire-cli/commands/pty/whitelist.go c4-vis-cli
package clipty

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var whitelistCmd = &cobra.Command{
	Use:   "whitelist [ls|add|rm|clear] [pk]...",
	Short: "Show or change which PKs may use this visor's pty, live",
	Long: `Show or change pty.whitelist, the PKs allowed to use this visor's pty,
sftp and RPC besides its hypervisors. A change applies to the running pty
host at once (an added key can connect, a removed key is refused on its next
connection) and is written to the config and skywire.conf.

The visor's own key and its configured hypervisors are allowed implicitly.
They are listed as implicit, and rm and clear leave them alone. To take a
hypervisor's access away, remove it from the hypervisor config with
'skywire cli visor hv rm <pk>'.

Examples:
  skywire cli pty whitelist                 # list
  skywire cli pty whitelist add <pk>...
  skywire cli pty whitelist rm <pk>...
  skywire cli pty whitelist clear           # empty pty.whitelist
  skywire cli pty whitelist ls --via <pk>   # a remote visor`,
	Args:                  cobra.ArbitraryArgs,
	DisableFlagsInUseLine: true,
	Run: func(cmd *cobra.Command, args []string) {
		op, pks, err := whitelistArgsParse(args)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		c, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		var wl *visorapi.PtyWhitelist
		if op == "ls" {
			wl, err = c.PtyWhitelist()
		} else {
			wl, err = c.PtyWhitelistEdit(op, pks)
		}
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), wl, whitelistRender(wl))
	},
}

// whitelistArgsParse splits the arguments into an op and its PKs.
func whitelistArgsParse(args []string) (string, []cipher.PubKey, error) {
	if len(args) == 0 {
		return "ls", nil, nil
	}
	op := args[0]
	switch op {
	case "ls", "clear":
		if len(args) > 1 {
			return "", nil, fmt.Errorf("%s takes no PKs", op)
		}
		return op, nil, nil
	case "add", "rm":
	default:
		return "", nil, fmt.Errorf("unknown action %q: want ls, add, rm or clear", op)
	}
	if len(args) == 1 {
		return "", nil, fmt.Errorf("%s needs at least one PK", op)
	}
	pks := make([]cipher.PubKey, 0, len(args)-1)
	for _, a := range args[1:] {
		var pk cipher.PubKey
		if err := pk.Set(a); err != nil {
			return "", nil, fmt.Errorf("%q: %w", a, err)
		}
		pks = append(pks, pk)
	}
	return op, pks, nil
}

func whitelistRender(wl *visorapi.PtyWhitelist) string {
	var b strings.Builder
	for _, e := range wl.Entries {
		b.WriteString(e.PK.Hex())
		if e.Implicit {
			src := make([]string, 0, len(e.Sources))
			for _, s := range e.Sources {
				src = append(src, string(s))
			}
			fmt.Fprintf(&b, "  implicit (%s)", strings.Join(src, ", "))
		}
		b.WriteByte('\n')
	}
	if len(wl.Whitelist) == 0 {
		b.WriteString("(pty.whitelist is empty)\n")
	}
	return b.String()
}
