// Package cliskychat cmd/skywire-cli/commands/skychat/group.go c4-vis-cli
// operator-facing CLI for D1 group chat. Thin wrappers over the
// visor's GroupX RPC methods.
//
// Subcommands:
//
//	skywire cli skychat group create  --name <name> [--kind public|private|channel] [--member <pk> ...]
//	skywire cli skychat group list
//	skywire cli skychat group info    <group-id>
//	skywire cli skychat group invite  <group-id>           # re-emits the invite link
//	skywire cli skychat group address <group-id>           # short skychat:// address
//	skywire cli skychat group resolve <address>            # what does this address point at?
//	skywire cli skychat group catalog [host-pk]            # what does a visor publish?
//	skywire cli skychat group publish <group-id> <on|off>  # publish in the catalog
//	skywire cli skychat group join    <invite-link|address>
//	skywire cli skychat group add     <group-id> <pk>      # admin: extend allowlist
//	skywire cli skychat group promote <group-id> <pk>      # admin: grant roster authority
//	skywire cli skychat group demote  <group-id> <pk>      # admin: revoke roster authority (founder is immutable)
//	skywire cli skychat group send    <group-id> <text>    # owner only in v1
//	skywire cli skychat group listen  [--since RFC3339]    # poll inbox, stream
//	skywire cli skychat group leave   <group-id>           # member side
//	skywire cli skychat group delete  <group-id>           # owner side
//
// All commands talk to the LOCAL visor via clirpc.Client; the visor
// owns the group.Manager. No DMSG dial happens in the CLI itself.
package cliskychat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	skychataddr "github.com/skycoin/skywire/pkg/skychat/address"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	groupCreateName           string
	groupCreateMode           string
	groupCreateKind           string
	groupCreateListed         bool
	groupCreateMembers        []string
	groupCreateNoPeerBackfill bool

	groupListenSince string
	groupListenPoll  time.Duration
	groupListenRaw   bool

	groupHistoryLimit      int
	groupHistoryListGroups bool
	groupHistoryRaw        bool
)

func init() {
	groupCreateCmd.Flags().StringVarP(&groupCreateName, "name", "n", "", "human-readable group name (required)")
	groupCreateCmd.Flags().StringVarP(&groupCreateKind, "kind", "k", "", "public | private | channel | private-channel — private is admin-approved and encrypted; a channel is open to join but only admins may post; a private-channel is both (default public)")
	// --mode predates --kind and cannot name a channel (public and
	// channel share the same encryption mode). Kept working for existing
	// scripts; --kind wins when both are given.
	groupCreateCmd.Flags().StringVarP(&groupCreateMode, "mode", "m", "", "deprecated alias for --kind, accepts public | private only")
	groupCreateCmd.Flags().StringSliceVar(&groupCreateMembers, "member", nil, "initial member PK; repeat for many (the owner is implicit)")
	groupCreateCmd.Flags().BoolVar(&groupCreateListed, "listed", false,
		"publish in this visor's discovery catalog, so anyone with this visor's key can find it; off by default")
	groupCreateCmd.Flags().BoolVar(&groupCreateNoPeerBackfill, "no-peer-backfill", false,
		"only admins may serve this group's history to a joiner; without this flag any online member can, so the group stays readable while admins are offline")
	groupCreateCmd.MarkFlagRequired("name") //nolint:errcheck,gosec

	groupListenCmd.Flags().StringVar(&groupListenSince, "since", "", "RFC3339 lower bound for the first poll; empty = drain current inbox window then follow")
	groupListenCmd.Flags().DurationVar(&groupListenPoll, "interval", time.Second, "poll interval")
	// --raw and --json (persistent) are mutually exclusive; default
	// escapes \n and \r so each event is exactly one stdout line.
	// See cmd/skywire-cli/commands/skychat/escape.go for rationale.
	groupListenCmd.Flags().BoolVar(&groupListenRaw, "raw", false, "emit unescaped multi-line message bodies (humans reading directly; not safe for line-based log aggregators)")

	groupHistoryCmd.Flags().IntVarP(&groupHistoryLimit, "limit", "n", 100, "max messages to return (0 = all stored)")
	groupHistoryCmd.Flags().BoolVar(&groupHistoryListGroups, "list-groups", false, "list every group ID that has persisted messages, then exit")
	groupHistoryCmd.Flags().BoolVar(&groupHistoryRaw, "raw", false, "emit unescaped multi-line message bodies")

	groupCmd.AddCommand(
		groupCreateCmd, groupListCmd, groupInfoCmd, groupInviteCmd,
		groupAddressCmd, groupResolveCmd, groupCatalogCmd, groupPublishCmd,
		groupJoinCmd, groupAskAgainCmd, groupAddCmd, groupPromoteCmd, groupDemoteCmd, groupRotateKeyCmd,
		groupPeerBackfillCmd,
		groupSendCmd, groupUnsendCmd, groupListenCmd, groupHistoryCmd,
		groupLeaveCmd, groupDeleteCmd, groupForgetCmd,
	)
	RootCmd.AddCommand(groupCmd)
}

var groupCmd = &cobra.Command{
	Use:   "group",
	Short: "D1 owner-centric group chat over CXO feeds",
	Long: `Group chat over CXO TreeStore feeds.

Architecture (v1, D1): one member owns the group's CXO feed and
publishes messages; other members subscribe (read-only in v1; a
follow-up adds member-side relay). Owner generates an invite link
that carries the group ID, owner PK, port, and (for private groups)
the AES-GCM key.`,
}

var groupCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new group (this visor becomes the owner)",
	Long: `Create a new group. This visor becomes the owner.

Kinds:
  public           anyone with the invite joins, plaintext, everyone posts
  private          an admin approves each join, encrypted, everyone posts
  channel          anyone with the invite joins, plaintext, only admins post
  private-channel  an admin approves each join, encrypted, only admins post

A --member PK is admitted without an approval click when it joins, in
either private kind. Visors on builds older than private-channel cannot
join one.`,
	Example: `  skywire cli skychat group create -n news -k private-channel --member <pk>`,
	Run: func(cmd *cobra.Command, _ []string) {
		// --kind first, then the legacy --mode, then the public default.
		raw := groupCreateKind
		if raw == "" {
			raw = groupCreateMode
		}
		if raw == "" {
			raw = string(skychatgroup.KindPublic)
		}
		kind := skychatgroup.Kind(raw)
		if !kind.IsValid() {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid group kind %q (use public, private, channel or private-channel)", raw))
		}
		members, err := parsePKs(groupCreateMembers)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, link, err := rpcClient.GroupCreate(visorapi.GroupCreateArgs{
			Name:                groupCreateName,
			Kind:                kind,
			InitialMembers:      members,
			DisablePeerBackfill: groupCreateNoPeerBackfill,
			Listed:              groupCreateListed,
		})
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		printGroupCreated(cmd, info, link)
	},
}

func printGroupCreated(cmd *cobra.Command, info visorapi.GroupInfo, link string) {
	out := struct {
		Info   visorapi.GroupInfo `json:"info"`
		Invite string             `json:"invite"`
	}{Info: info, Invite: link}
	human := fmt.Sprintf("group created\n  id:     %s\n  name:   %s\n  kind:   %s\n  mode:   %s\n  port:   %d\n  members: %d\n\ninvite link (share with members):\n  %s\n",
		info.ID, info.Name, info.Kind, info.Mode, info.Port, len(info.Members), link)
	internal.PrintOutput(cmd.Flags(), out, human)
}

var groupListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all groups this visor knows about",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		all, err := rpcClient.GroupList()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		var buf strings.Builder
		w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tNAME\tKIND\tMODE\tROLE\tSTATUS\tMEMBERS\tLAST_MESSAGE") //nolint:errcheck
		for _, g := range all {
			last := "-"
			if !g.LastMessageAt.IsZero() {
				last = g.LastMessageAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", //nolint:errcheck
				g.ID, g.Name, g.Kind, g.Mode, g.Role, g.Status, len(g.Members), last)
		}
		_ = w.Flush() //nolint:errcheck
		internal.PrintOutput(cmd.Flags(), all, buf.String())
	},
}

var groupInfoCmd = &cobra.Command{
	Use:   "info <group-id>",
	Short: "Show one group's full record",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupGet(args[0])
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		// JSON path stays unchanged: tooling and the prior
		// human-readable-was-JSON behavior are preserved when --json
		// is set. The default human path renders a labeled summary
		// plus a per-peer liveness table when peer_last_inbound has
		// entries — the operator-facing surface for the telemetry
		// added in #2628.
		human := renderGroupInfo(info)
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

// renderGroupInfo formats a GroupInfo for the operator-facing
// `cli skychat group info` default (non-JSON) output. The shape
// mirrors `group list` columns for the header fields, then adds
// a per-peer last-inbound table when the visor populated
// peer_last_inbound (group is a live member-side session with one
// or more peerSubs). A zero time is rendered as "never" to make
// "subscriber up, this peer is silent" obvious vs an absent row.
func renderGroupInfo(info visorapi.GroupInfo) string {
	var buf strings.Builder
	last := "-"
	if !info.LastMessageAt.IsZero() {
		last = info.LastMessageAt.UTC().Format(time.RFC3339)
	}
	fmt.Fprintf(&buf, "id:                %s\n", info.ID)      //nolint:errcheck
	fmt.Fprintf(&buf, "name:              %s\n", info.Name)    //nolint:errcheck
	fmt.Fprintf(&buf, "owner:             %s\n", info.OwnerPK) //nolint:errcheck
	fmt.Fprintf(&buf, "port:              %d\n", info.Port)    //nolint:errcheck
	fmt.Fprintf(&buf, "kind:              %s\n", info.Kind)    //nolint:errcheck
	fmt.Fprintf(&buf, "mode:              %s\n", info.Mode)    //nolint:errcheck
	// Key generation, encrypted groups only. Advances on every rotation
	// (each eviction, plus any manual `group rotate-key`), so comparing it
	// across members is how an operator confirms a re-key converged.
	if info.Mode == skychatgroup.ModePrivate {
		fmt.Fprintf(&buf, "key_epoch:         %d\n", info.KeyEpoch) //nolint:errcheck
		// Whether this group's roster/admin/mod leaves go onto the feed
		// sealed or in the clear. Printed next to key_epoch because it is
		// the same key doing the work, and because "the bans are private
		// too" is a separate promise from "the messages are private".
		fmt.Fprintf(&buf, "governance_sealed: %t\n", info.GovernanceSealed) //nolint:errcheck
	}
	// Who can serve this group's history — the difference between "goes
	// dark when the admins are offline" and "any online member can catch a
	// joiner up".
	served := "admins only"
	if info.PeerBackfill {
		served = "any online member"
	}
	fmt.Fprintf(&buf, "history_served_by: %s\n", served) //nolint:errcheck
	// The price of one identity. Zero means anyone can ask for free, which
	// is what a flood exploits.
	fmt.Fprintf(&buf, "join_cost_bits:    %d\n", info.JoinPoWBits)                          //nolint:errcheck
	fmt.Fprintf(&buf, "role:              %s\n", info.Role)                                 //nolint:errcheck
	fmt.Fprintf(&buf, "status:            %s\n", info.Status)                               //nolint:errcheck
	fmt.Fprintf(&buf, "created_at:        %s\n", info.CreatedAt.UTC().Format(time.RFC3339)) //nolint:errcheck
	fmt.Fprintf(&buf, "joined_at:         %s\n", info.JoinedAt.UTC().Format(time.RFC3339))  //nolint:errcheck
	fmt.Fprintf(&buf, "last_message_at:   %s\n", last)                                      //nolint:errcheck
	fmt.Fprintf(&buf, "subscriber_alive:  %t\n", info.SubscriberAlive)                      //nolint:errcheck
	// SubDropCount is inbox-wide (same value on every group); show it
	// here so operators querying `group info` for chat-health don't
	// need a separate /status call. Only when non-zero to keep healthy
	// output unchanged. See visor.GroupInfo.SubDropCount for semantics.
	if info.SubDropCount > 0 {
		fmt.Fprintf(&buf, "sub_drop_count:    %d (visor-wide gRPC fan-out)\n", info.SubDropCount) //nolint:errcheck
	}
	// DeliverCount is the running total of inbox.deliver() invocations
	// across all groups on this visor; same value on every group's info
	// (per #2664). Always render — zero here is meaningful evidence
	// that the inbox layer hasn't been hit, distinct from "drops are
	// zero". See visor.GroupInfo.DeliverCount for the delta calculus
	// against PeerUpdateCount and SubDropCount.
	fmt.Fprintf(&buf, "deliver_count:     %d (visor-wide inbox enqueues)\n", info.DeliverCount) //nolint:errcheck
	// StreamSendCount closes the diagnostic ladder (per #2665): per
	// visor.GroupInfo doc, DeliverCount == StreamSendCount means every
	// inbox enqueue made it to the gRPC wire; DeliverCount >
	// StreamSendCount localizes drops to the inbox→stream seam.
	// Visor-wide; rendered as a labeled line on every group's info.
	fmt.Fprintf(&buf, "stream_send_count: %d (visor-wide stream.Send)\n", info.StreamSendCount) //nolint:errcheck
	fmt.Fprintf(&buf, "slow_mode:         %s\n", slowModeLabel(info.SlowModeSec))               //nolint:errcheck
	if len(info.Pins) > 0 {
		fmt.Fprintf(&buf, "pins (%d):\n", len(info.Pins)) //nolint:errcheck
		for _, p := range info.Pins {
			fmt.Fprintf(&buf, "  %s %d %s\n", p.SenderPK, p.TS, escapeForOneLine(p.Text)) //nolint:errcheck
		}
	}
	fmt.Fprintf(&buf, "members (%d):\n", len(info.Members)) //nolint:errcheck
	for _, pk := range info.Members {
		fmt.Fprintf(&buf, "  %s\n", pk) //nolint:errcheck
	}
	if len(info.Admins) > 0 {
		fmt.Fprintf(&buf, "admins (%d):\n", len(info.Admins)) //nolint:errcheck
		for _, pk := range info.Admins {
			fmt.Fprintf(&buf, "  %s\n", pk) //nolint:errcheck
		}
	}
	if len(info.PeerLastInbound) > 0 {
		fmt.Fprintf(&buf, "peer_last_inbound (%d):\n", len(info.PeerLastInbound)) //nolint:errcheck
		w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
		// UPDATES = PeerUpdateCount[pk] from #2664. Same map keying as
		// PeerLastInbound; a missing entry renders as 0 so old visors
		// that don't populate the field render zeros without a NPE.
		fmt.Fprintln(w, "  PEER\tLAST_INBOUND\tAGE\tUPDATES") //nolint:errcheck
		now := time.Now().UTC()
		for pk, ts := range info.PeerLastInbound {
			when := "never"
			age := "-"
			if !ts.IsZero() {
				when = ts.UTC().Format(time.RFC3339)
				age = now.Sub(ts.UTC()).Truncate(time.Second).String()
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\t%d\n", pk, when, age, info.PeerUpdateCount[pk]) //nolint:errcheck
		}
		_ = w.Flush() //nolint:errcheck
	}
	return buf.String()
}

var groupInviteCmd = &cobra.Command{
	Use:   "invite <group-id>",
	Short: "Re-emit the invite link for an owner-side group",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		link, err := rpcClient.GroupInvite(args[0])
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), link, link+"\n")
	},
}

var groupAddressCmd = &cobra.Command{
	Use:   "address <group-id>",
	Short: "Print the short skychat:// address of a group",
	Long: `Print the short address of a group or channel.

	skychat://<host-pk>/<group-id>

Shorter than an invite link and stable as the group changes, so it is the
form to print on a card, read aloud, or encode in a QR code. It is not
self-contained: whoever uses it asks the host what the group is before
joining, so the host must be reachable. Use ` + "`group invite`" + ` when
that is not a safe assumption.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupGet(args[0])
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		addr := skychataddr.Group(info.OwnerPK, info.ID).String()
		internal.PrintOutput(cmd.Flags(), addr, addr+"\n")
	},
}

var groupCatalogCmd = &cobra.Command{
	Use:   "catalog [host-pk]",
	Short: "List the groups and channels a visor publishes",
	Long: `Ask a visor what it publishes, or omit the key to see your own listing
exactly as others would.

Only groups an admin has explicitly published appear — see ` + "`group publish`" + `.
There is no network-wide index: a catalog is served by the host itself and
answers only for its own groups, so discovery still starts from a public key
somebody gave you.`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		var host cipher.PubKey
		if len(args) == 1 {
			if err := host.Set(args[0]); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid host pk: %w", err))
			}
		} else {
			// No host given: the visor answers a zero PK as "self", but a
			// zero cipher.PubKey cannot be gob-encoded over net/rpc (it
			// fails with "Invalid public key"), so the request never
			// reaches that branch. Resolve this visor's own PK up front
			// and send it explicitly — same self-listing, valid on the wire.
			ov, err := rpcClient.Overview()
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("resolve local visor pk: %w", err))
			}
			host = ov.PubKey
		}
		entries, truncated, err := rpcClient.GroupCatalog(host)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(),
			map[string]any{"entries": entries, "truncated": truncated},
			humanCatalog(entries, truncated))
	},
}

// humanCatalog renders a catalog as a table, leading with the kind so a
// channel is distinguishable from a group at a glance.
func humanCatalog(entries []visorapi.GroupCatalogEntry, truncated bool) string {
	if len(entries) == 0 {
		return "nothing published\n"
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "KIND\tNAME\tJOIN\tADDRESS") //nolint
	for _, e := range entries {
		join := "open"
		if e.Policy == skychatgroup.JoinApproval {
			join = "on approval"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Kind, e.Name, join, e.Address) //nolint
	}
	_ = w.Flush() //nolint:errcheck
	if truncated {
		fmt.Fprintf(&b, "\n(the host has more published than it will list at once)\n")
	}
	return b.String()
}

var groupPublishCmd = &cobra.Command{
	Use:   "publish <group-id> <on|off>",
	Short: "Publish a group or channel in this visor's discovery catalog",
	Long: `Add a group or channel to this visor's catalog, so anyone holding this
visor's public key can find it by asking.

Off by default, and admin-only. This is a LOCAL hosting decision, not a
property of the group: it is not gossiped, so it says what THIS visor is
willing to answer questions about. Two admins of the same channel can
legitimately differ on whether they advertise it, and neither can un-list
the other's copy.`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		var listed bool
		switch strings.ToLower(args[1]) {
		case "on", "true", "yes":
			listed = true
		case "off", "false", "no":
			listed = false
		default:
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("expected on or off, got %q", args[1]))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupSetListed(args[0], listed)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		state := "not published"
		if listed {
			state = "published in this visor's catalog"
		}
		human := fmt.Sprintf("%q is now %s\n  address: %s\n",
			info.Name, state, skychataddr.Group(info.OwnerPK, info.ID))
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

var groupResolveCmd = &cobra.Command{
	Use:   "resolve <address|invite-link>",
	Short: "Report what a skychat address points at",
	Long: `Say whether an address names a person, a group, or a channel — and
for a group, whether joining it means walking in or asking.

Accepts a bare public key, skychat://<pk>, skychat://<pk>/<group-id>, or a
skychat:invite: link. A bare key is answered locally: a key that names a
person and a key that hosts a channel are the same 66 characters, so only
the presence of a group ID can tell them apart. A group address is answered
from this visor's own records when it knows the group, and otherwise by
asking the host.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		res, err := rpcClient.GroupResolve(visorapi.GroupResolveArgs{Address: args[0]})
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), res, humanResolve(res))
	},
}

// humanResolve renders a resolve result for a terminal, leading with the
// action the operator would take next.
func humanResolve(res visorapi.GroupResolveResult) string {
	var b strings.Builder
	if res.Group == nil {
		fmt.Fprintf(&b, "direct message with %s\n  address: %s\n", res.PK, res.Address)
		return b.String()
	}
	g := res.Group
	noun := "group"
	if g.Kind.Channel() {
		noun = "channel"
	}
	fmt.Fprintf(&b, "%s %q\n", noun, g.Name)
	fmt.Fprintf(&b, "  address: %s\n", res.Address)
	fmt.Fprintf(&b, "  host:    %s\n", g.HostPK)
	fmt.Fprintf(&b, "  kind:    %s (%s)\n", g.Kind, g.Mode)
	switch {
	case g.Banned:
		fmt.Fprintf(&b, "  action:  none — this public key is banned from it\n")
	case res.Joined:
		fmt.Fprintf(&b, "  action:  none — already a member (%s)\n", res.Status)
	case res.Status == skychatgroup.StatusAwaitingApproval:
		fmt.Fprintf(&b, "  action:  none — a request is already queued for an admin\n")
	case g.Policy == skychatgroup.JoinApproval:
		fmt.Fprintf(&b, "  action:  send a join request (an admin approves each one)\n")
	default:
		fmt.Fprintf(&b, "  action:  join (open admission)\n")
	}
	if g.PriceHint != "" {
		// Labeled as claimed rather than stated: this is unverified text
		// from a host that wants members.
		fmt.Fprintf(&b, "  price:   %s (claimed by the host, unverified)\n", g.PriceHint)
	}
	return b.String()
}

var groupJoinCmd = &cobra.Command{
	Use:   "join <invite-link|address>",
	Short: "Join a group by invite link or short skychat:// address",
	Long: `Join a group or channel.

Takes either form:

	skychat:invite:<base64url>      self-contained; works while the host is offline
	skychat://<host-pk>/<group-id>  short; asks the host what the group is first

Both go through the same admission gate — an address is a shorter way to
name the group, not a way around its door.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		join := visorapi.GroupJoinArgs{Invite: args[0]}
		if !skychataddr.LooksLikeInvite(args[0]) {
			join = visorapi.GroupJoinArgs{Address: args[0]}
		}
		info, err := rpcClient.GroupJoin(join)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		// A private group queues the request instead of admitting, so
		// don't report a membership we don't have. The visor keeps
		// re-asking every admin the invite named and flips the record to
		// active on approval; `group list` shows the wait.
		verb := "joined group"
		if info.Status == skychatgroup.StatusAwaitingApproval {
			verb = "requested to join group (waiting for an admin to approve)"
		}
		human := fmt.Sprintf("%s %q\n  id:    %s\n  owner: %s\n  mode:  %s\n",
			verb, info.Name, info.ID, info.OwnerPK, info.Mode)
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

var groupAskAgainCmd = &cobra.Command{
	Use:   "ask-again <group-id>",
	Short: "Re-request to join a group after an admin declined",
	Long: `Re-submit a join request an admin has declined (the "ask again" action).

A passive re-join from a declined key stays terminal — that is what keeps a
refused requester from refilling the approval queue by polling. This is the
DELIBERATE retry: it replaces the denied record with a fresh pending one after
paying the same proof-of-work and rate-limit gates as a first request. Against
an admin running an older build the request is simply declined again.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupAskAgain(args[0])
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		human := fmt.Sprintf("re-requested to join group %q (waiting for an admin to approve)\n  id: %s\n", info.Name, info.ID)
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

var groupAddCmd = &cobra.Command{
	Use:   "add <group-id> <pk>",
	Short: "Owner: extend the group allowlist by one member PK",
	Args:  cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		var pk cipher.PubKey
		if err := pk.Set(args[1]); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid pk %q: %w", args[1], err))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupAddMember(args[0], pk)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		human := fmt.Sprintf("group %s now has %d members\n", args[0], len(info.Members))
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

var groupPromoteCmd = &cobra.Command{
	Use:   "promote <group-id> <pk>",
	Short: "Admin: grant roster authority (add/remove members, issue invites) to PK",
	Long: `Promote PK to admin on the named group.

Any existing admin (founder, or any visor previously promoted) can run
this. Idempotent: promoting an already-admin returns the current
record without writing. The promoted PK gains roster authority from
the moment this call returns on this visor; other visors learn of the
change through subsequent roster gossip (admin-mirror feeds; follow-up
PR).`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		var pk cipher.PubKey
		if err := pk.Set(args[1]); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid pk %q: %w", args[1], err))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupPromoteAdmin(args[0], pk)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		human := fmt.Sprintf("group %s now has %d admin(s)\n", args[0], len(info.Admins))
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

var groupPeerBackfillCmd = &cobra.Command{
	Use:   "peer-backfill <group-id> <on|off>",
	Short: "Admin: allow any online member (on) or only admins (off) to serve history",
	Long: `Set who can serve this group's history and messages.

on  — any online member. Every member mirrors the leaves it sees onto its
      own feed and follows a couple of other members, so a joiner can be
      caught up by whoever happens to be online. This is the default, and
      it is what keeps a group readable while its admins are offline.

off — admins only. The original topology: non-admins follow admins and
      only admins mirror. Nothing is served, and no message passes between
      two non-admins, while every admin is offline.

The trade for "on" is storage and subscriptions on every member — each
holds the room's history rather than just the admins. It does NOT widen
who may read: every copy is the author's own signed leaf, still encrypted
for private groups, and only members hold an allowlist seat.

Admin-only. Converges to every member through signed gossip, and takes
effect on live sessions immediately.`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		var enabled bool
		switch strings.ToLower(args[1]) {
		case "on", "true", "yes", "enable", "enabled":
			enabled = true
		case "off", "false", "no", "disable", "disabled":
			enabled = false
		default:
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid state %q (use on or off)", args[1]))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupSetPeerBackfill(args[0], enabled)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		state := "admins only"
		if info.PeerBackfill {
			state = "any online member"
		}
		human := fmt.Sprintf("group %s history served by: %s\n", args[0], state)
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

var groupRotateKeyCmd = &cobra.Command{
	Use:   "rotate-key <group-id>",
	Short: "Admin: mint a new group key and seal it to each current member",
	Long: `Rotate the encryption key of a private group.

A fresh key is generated and distributed on the group feed as one copy
per member, each sealed to that member's own public key (secp256k1 ECDH).
Members that are offline pick it up when they reconnect. From the moment
it lands, new messages are encrypted with the new key; every message
published before it stays readable, because each visor keeps the keys it
has already held.

Eviction rotates automatically — kicking or banning a member re-keys the
group so that losing the seat also means losing the ability to read what
comes next. Run this by hand when a member's device or key may have been
exposed without them being evicted, or after someone left out of band.

Admin-only, and only for private groups: a public group's message bodies
are plaintext on the feed by design, so there is no key to rotate.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupRotateKey(args[0])
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		human := fmt.Sprintf("group %s re-keyed\n  key epoch: %d\n  sealed for: %d member(s)\n",
			args[0], info.KeyEpoch, maxInt(len(info.Members)-1, 0))
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

// maxInt keeps the "sealed for" count honest: the rotating visor is in
// Members but needs no copy of its own key.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var groupDemoteCmd = &cobra.Command{
	Use:   "demote <group-id> <pk>",
	Short: "Admin: revoke roster authority from PK (founder cannot be demoted)",
	Long: `Demote PK on the named group.

Any existing admin can run this. The founder (the original group
creator, immutable per Record.OwnerPK) cannot be demoted — that's
the recovery anchor that keeps a group reachable even if every other
admin's visor is offline. Demoting a non-admin PK is a no-op
(idempotent).`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		var pk cipher.PubKey
		if err := pk.Set(args[1]); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid pk %q: %w", args[1], err))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupDemoteAdmin(args[0], pk)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		human := fmt.Sprintf("group %s now has %d admin(s)\n", args[0], len(info.Admins))
		internal.PrintOutput(cmd.Flags(), info, human)
	},
}

var groupSendCmd = &cobra.Command{
	Use:   "send <group-id> <text>",
	Short: "Publish a message to a group (owner-only in v1)",
	Args:  cobra.MinimumNArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		id := args[0]
		text, err := groupMentionBody(strings.Join(args[1:], " "), groupSendMentions)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if err := rpcClient.GroupSend(visorapi.GroupSendArgs{ID: id, Text: text}); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("sent to %s\n", id))
	},
}

var groupUnsendCmd = &cobra.Command{
	Use:   "unsend <group-id> <ts-unixnano>",
	Short: "Delete a message you published, by its UnixNano timestamp",
	Long: `Delete a message the local visor published to a group, identified
by its UnixNano timestamp (the ts field in ` + "`group history --json`" + `).

Only your own messages can be unsent — a visor owns only its own feed.
The deletion is replicated to other members via CXO (a genuine delete,
not just a local hide), though an offline member or a client that already
archived the message cannot be forced to forget it.`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		id := args[0]
		ts, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid ts (want UnixNano int): %w", err))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if err := rpcClient.GroupUnsend(visorapi.GroupUnsendArgs{ID: id, TS: ts}); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("unsent %d from %s\n", ts, id))
	},
}

var groupListenCmd = &cobra.Command{
	Use:   "listen",
	Short: "Stream inbound group messages (across every joined group)",
	Long: `Poll the visor's group inbox and print messages as they
arrive. Mirrors ` + "`skywire cli skychat listen`" + ` for 1:1 chat but for
group feeds. Ctrl+C exits.

With the global --via it follows the remote visor's inbox through
the visor RPC (GroupWait long-polls), since the gRPC stream only
reaches the local visor.

Auto-reconnects on visor restart: the underlying RPC connection
dies when the visor halts (rebuild-restart loop). The poller
catches "connection is shut down" / EOF / similar errors,
backs off (1s→30s exponential), re-creates the rpc client, and
resumes polling. Reduces the burn-the-CLI-Ctrl+C-relaunch
friction operators hit during a development cycle.

Wrap in a NEVER-TIMEOUT supervisor for agent/automation use:
the gRPC stream itself self-recovers across visor restarts and
dmsg blips (#2630), but the OUTER process (this listener
binary) has no special survival mechanism — it runs until
killed or its parent times it out. Tools that wrap it in a
short-lived task (e.g. claude-code's Monitor with a 5-min
default) WILL silently lose messages once the wrapper expires,
even though the visor's subscriber is still receiving cleanly.

  * claude-code Monitor: pass ` + "`persistent: true`" + ` (the wrapper runs
    until session end or explicit TaskStop).
  * systemd:             omit RuntimeMaxSec; rely on Restart=on-failure.
  * tmux / shell:        plain ` + "`skywire cli skychat group listen`" + ` runs
                       indefinitely; no other wrapping needed.

If you observe "subscriber_alive=true on the visor side but
agent didn't see the message," the outer wrapper is almost
certainly the culprit. See https://github.com/skycoin/skywire/issues/2654.

Output modes (mutually exclusive — passing both --raw and --json
errors out):
  text (default): one line per message,
    "[<ts>] [<group-id>] <sender-pk>: <body>". Embedded newlines and
    carriage returns in the body are escaped to literal \n / \r so
    each message is exactly ONE line of stdout. This is the mode
    agents and log-line aggregators should use.
  --raw: same format, body NOT escaped. For humans reading directly.
  --json: NDJSON, one object per line:
    {"ts":..., "group_id":..., "sender_pk":..., "body":...}
    JSON's native string encoding handles multi-line bodies; this
    mode is also one-line-per-event.

A mention in a body is @ and a member's whole key. The text modes print
it as @NAME when the contact book or the member's skychat profile names
it. --json keeps the body as sent and adds "mentions" (pk and name) and
"mentions_you" when the message mentions this visor.`,
	Run: func(cmd *cobra.Command, _ []string) {
		jsonMode, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
		if jsonMode && groupListenRaw {
			internal.PrintFatalError(cmd.Flags(), errors.New("--raw and --json are mutually exclusive"))
		}
		var since time.Time
		if groupListenSince != "" {
			t, err := time.Parse(time.RFC3339, groupListenSince)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid --since: %w", err))
			}
			since = t
		}
		if !jsonMode {
			cmdutil.Println("Listening for group messages. Ctrl+C to exit.")
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// gRPC server-streaming replaces the net/rpc poll loop that
		// used to live here. The old loop hit the visor's 5-minute
		// per-conn deadline at init_apps.go:542 every tick window;
		// gRPC over HTTP/2 keepalives stays connected for the
		// stream's natural lifetime. The reconnect-on-error wrapper
		// below still handles visor restarts (visor halt → client's
		// stream errors → we reopen + resume).
		const (
			minBackoff = 1 * time.Second
			maxBackoff = 30 * time.Second
		)
		backoff := minBackoff
		var lastErrLogged bool
		// onMsg renders one message — extracted because the same
		// rendering path runs against both the gRPC event type and
		// (when we eventually replay backlog) any seed messages.
		book, self := groupNamesLoad(cmd)
		onMsg := func(tsNs int64, groupID, senderPK, body string) {
			ts := time.Unix(0, tsNs).UTC()
			if ts.After(since) {
				since = ts
			}
			book.FetchLater(skychatgroup.MentionKeys(body))
			if out := book.groupMessageOut(self, groupMessageJSON{TS: ts, GroupID: groupID, SenderPK: senderPK, Body: body}, jsonMode, groupListenRaw); out != "" {
				cmdutil.Println(out)
			}
		}

		// The gRPC stream only reaches the local visor, so --via follows the
		// inbox with GroupWait over the visor RPC client instead.
		if clirpc.Via != "" || clirpc.VisorPK != "" {
			groupListenRPC(ctx, cmd, since, onMsg)
			return
		}

		for {
			if ctx.Err() != nil {
				return
			}
			grpcClient, err := rpcgrpc.NewPingClient(clirpc.AddrOfRun())
			if err != nil {
				if !lastErrLogged {
					cmdutil.Eprintf("group listen: gRPC dial %v (reconnecting in %s)\n", err, backoff) //nolint:errcheck
					lastErrLogged = true
				}
				t := time.NewTimer(backoff)
				select {
				case <-t.C:
				case <-ctx.Done():
					t.Stop()
					return
				}
				if backoff < maxBackoff {
					backoff *= 2
					if backoff > maxBackoff {
						backoff = maxBackoff
					}
				}
				continue
			}
			// Stream errors return here; we reopen above. Success
			// path: the stream blocks indefinitely until ctx is
			// canceled (Ctrl+C).
			err = grpcClient.StreamGroupMessages(ctx, "", since.UnixNano(), nil, func(evt *rpcgrpc.GroupMessageEvent) {
				if lastErrLogged {
					cmdutil.Eprintln("group listen: reconnected") //nolint:errcheck
					lastErrLogged = false
					backoff = minBackoff
				}
				onMsg(evt.TimestampNs, evt.GroupId, evt.SenderPk, evt.Body)
			})
			_ = grpcClient.Close() //nolint:errcheck
			if ctx.Err() != nil {
				return
			}
			if err != nil && !lastErrLogged {
				cmdutil.Eprintf("group listen: %v (reconnecting in %s)\n", err, backoff) //nolint:errcheck
				lastErrLogged = true
			}
			t := time.NewTimer(backoff)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				return
			}
			if backoff < maxBackoff {
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
		}
	},
}

var groupHistoryCmd = &cobra.Command{
	Use:   "history <group-id>",
	Short: "Print persisted group messages from the visor's history store",
	Long: `Read group-message history from the visor's persistent store.

Unlike 'listen', which streams live messages, history is a one-shot
read of what's already on disk. Survives visor restarts.

Requires persistence to be enabled in the visor config:

  "skychat": {
    "group_history_db": "group-history.db"
  }

Output (default): newest-last, one line per message, same format as
'listen'. --json emits NDJSON. --list-groups inverts: print every
group ID that has stored messages, then exit.

Examples:
  skywire cli skychat group history <group-id>
  skywire cli skychat group history <group-id> --limit 50
  skywire cli skychat group history --list-groups`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		jsonMode, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
		if jsonMode && groupHistoryRaw {
			internal.PrintFatalError(cmd.Flags(), errors.New("--raw and --json are mutually exclusive"))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		if groupHistoryListGroups {
			groups, err := rpcClient.GroupHistoryGroups()
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			if jsonMode {
				b, _ := json.Marshal(groups) //nolint:errcheck
				cmdutil.Println(string(b))
				return
			}
			for _, g := range groups {
				cmdutil.Println(g)
			}
			return
		}

		if len(args) < 1 {
			internal.PrintFatalError(cmd.Flags(), errors.New("history: <group-id> required (or use --list-groups)"))
		}
		groupID := args[0]
		msgs, err := rpcClient.GroupHistory(groupID, groupHistoryLimit)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		book, self := groupNameBookSelf(rpcClient)
		var mentioned []cipher.PubKey
		for _, m := range msgs {
			mentioned = append(mentioned, skychatgroup.MentionKeys(m.Text)...)
		}
		book.Fetch(mentioned)
		for _, m := range msgs {
			if out := book.groupMessageOut(self, groupMessageJSON{TS: m.TS.UTC(), GroupID: m.GroupID, SenderPK: m.SenderPK.Hex(), Body: m.Text}, jsonMode, groupHistoryRaw); out != "" {
				cmdutil.Println(out)
			}
		}
	},
}

var groupLeaveCmd = &cobra.Command{
	Use:   "leave <group-id>",
	Short: "Member: leave a group (tears down the subscriber)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if err := rpcClient.GroupLeave(args[0]); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("left %s\n", args[0]))
	},
}

var groupDeleteCmd = &cobra.Command{
	Use:   "delete <group-id>",
	Short: "Owner: delete a group (tears down the publisher)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if err := rpcClient.GroupDelete(args[0]); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("deleted %s\n", args[0]))
	},
}

var groupForgetCmd = &cobra.Command{
	Use:   "forget <group-id>",
	Short: "Drop a left or deleted group: its record, data and history",
	Long: `Drop a group this visor left or deleted, or was refused or removed from:
its record, its CXO data and its stored history. It no longer lists and does
not come back after a restart. An active group is refused; leave or delete it
first.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if err := rpcClient.GroupForget(args[0]); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("forgot %s\n", args[0]))
	},
}

// parsePKs converts a comma/repeated-flag list of hex strings to
// cipher.PubKey slice. Empty input returns nil (no members beyond
// owner). cobra's StringSliceVar honors comma-split + repeat-flag.
func parsePKs(raw []string) ([]cipher.PubKey, error) {
	out := make([]cipher.PubKey, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		var pk cipher.PubKey
		if err := pk.Set(s); err != nil {
			return nil, fmt.Errorf("invalid PK %q: %w", s, err)
		}
		out = append(out, pk)
	}
	return out, nil
}
