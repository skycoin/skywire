// Package cliskychat cmd/skywire-cli/commands/skychat/group_permissions.go c4-vis-cli
package cliskychat

import (
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// groupPinCmdBuild is "pin" or "unpin" of one message.
func groupPinCmdBuild(pin bool) *cobra.Command {
	use, short, done := "pin", "Pin a message for the whole group (admins, or members the group lets pin)", "pinned"
	if !pin {
		use, short, done = "unpin", "Unpin a pinned message", "unpinned"
	}
	return &cobra.Command{
		Use:   use + " <group-id> <sender-pk> <ts-unixnano>",
		Short: short,
		Long: short + `.

The timestamp is the ts field of ` + "`group history --json`" + `. ` + "`group info`" + `
lists the pins, newest first. Only the founder can unpin the founder's pins.`,
		Args: cobra.ExactArgs(3),
		Run: func(cmd *cobra.Command, args []string) {
			var pk cipher.PubKey
			if err := pk.Set(args[1]); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid pk %q: %w", args[1], err))
			}
			ts, err := strconv.ParseInt(args[2], 10, 64)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid ts (want UnixNano int): %w", err))
			}
			rpcClient, err := clirpc.Client(cmd.Flags())
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			info, err := rpcClient.GroupPin(visorapi.GroupPinArgs{ID: args[0], SenderPK: pk, TS: ts, Pin: pin})
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			internal.PrintOutput(cmd.Flags(), info.Pins, fmt.Sprintf("%s message %d from %s in group %s\n", done, ts, pk, args[0]))
		},
	}
}

var (
	groupPinCmd   = groupPinCmdBuild(true)
	groupUnpinCmd = groupPinCmdBuild(false)
)

func permissionKeys() string {
	names := make([]string, 0, len(skychatgroup.PermissionNames))
	for _, p := range skychatgroup.PermissionNames {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

var groupPermissionsCmd = &cobra.Command{
	Use:   "permissions <group-id> [key=on|off ...]",
	Short: "Show or set what members may do (admins set)",
	Long: `Show what non-admin members of a group may do, or as an admin change it.

Keys: ` + permissionKeys() + `.

Media kinds are decided by file name, the way the chat shows them, and GIFs
count as photos. Admins are exempt. Readers drop a member's message the
group does not allow, sent after the change, and the member's composer
refuses it.`,
	Example: `  skywire cli skychat group permissions <id>
  skywire cli skychat group permissions <id> photos=off links=off pin_messages=on`,
	Args: cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		var info visorapi.GroupInfo
		if len(args) == 1 {
			info, err = rpcClient.GroupGet(args[0])
		} else {
			set := make(map[string]bool, len(args)-1)
			for _, kv := range args[1:] {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("expected key=on|off, got %q", kv))
				}
				on, perr := parseOnOff(v)
				if perr != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("%s: %w", k, perr))
				}
				set[k] = on
			}
			info, err = rpcClient.GroupSetPermissions(visorapi.GroupPermissionsArgs{ID: args[0], Set: set})
		}
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), info.Permissions, permissionsTable(info))
	},
}

var groupSlowModeCmd = &cobra.Command{
	Use:   "slowmode <group-id> <off|10s|30s|1m|5m|15m|1h>",
	Short: "Admin: let each member send one message per interval",
	Long: `Admin: let each member send at most one message per interval.

The intervals are fixed windows counted from the Unix epoch, and a member's
first message in a window is the one every reader shows. Admins are exempt.`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		if _, err := skychatgroup.ParseSlowMode(args[1]); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		slow := args[1]
		if strings.EqualFold(slow, "off") || slow == "0" {
			slow = "off"
		}
		info, err := rpcClient.GroupSetPermissions(visorapi.GroupPermissionsArgs{ID: args[0], SlowMode: slow})
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), info, fmt.Sprintf("group %s slow mode: %s\n", args[0], slowModeLabel(info.SlowModeSec)))
	},
}

func parseOnOff(v string) (bool, error) {
	switch strings.ToLower(v) {
	case "on", "true", "yes", "1":
		return true, nil
	case "off", "false", "no", "0":
		return false, nil
	}
	return false, fmt.Errorf("expected on or off, got %q", v)
}

func slowModeLabel(sec uint32) string {
	if sec == 0 {
		return "off"
	}
	d := time.Duration(sec) * time.Second
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%ds", sec)
}

func permissionsTable(info visorapi.GroupInfo) string {
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, p := range skychatgroup.PermissionNames {
		state := "off"
		if info.Permissions[p.Name] {
			state = "on"
		}
		fmt.Fprintf(tw, "%s\t%s\n", p.Name, state) //nolint:errcheck
	}
	fmt.Fprintf(tw, "slow_mode\t%s\n", slowModeLabel(info.SlowModeSec)) //nolint:errcheck
	_ = tw.Flush()                                                      //nolint:errcheck
	return b.String()
}
