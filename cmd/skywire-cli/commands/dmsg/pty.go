// Package clidmsg cmd/skywire-cli/commands/dmsg/pty.go c4-vis-cli
package clidmsg

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/toqueteos/webbrowser"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	ptyPort            string
	ptyRpcAddr         string
	ptyPath            string
	ptyPK              string
	ptyURL             string
	ptyPkg             bool
	ptyLogger          = logging.MustGetLogger("dmsgpty")
	ptyExecTimeout     string
	ptyExecEnv         []string
	ptyExecRemoteUser  string
	ptyStartRemoteUser string
	// ptyVia, when set, bypasses the local dmsgpty-host RPC path and
	// dials the remote dmsgpty-host's direct-TCP listener instead.
	// Format: `tcp://<pk>@<host>:<port>`. The remote PK is pinned in
	// the noise XK handshake (host-key-check equivalent).
	ptyVia string
	// ptySK is the local identity used for the direct-TCP path's
	// noise handshake. The remote's whitelist gates on the resulting
	// PK, so callers wanting stable authorization should pin --sk
	// (or set DMSGPTY_SK in the environment). Unset = ephemeral.
	ptySK cipher.SecKey
	// ptyViaVisor, when true, borrows the local visor's secret key
	// from its config file for the --via tcp path's noise handshake.
	// Convenience for the common case of running the CLI on a host
	// that also runs a visor: the visor's PK is typically already
	// on the remote's whitelist, so the operator skips having to
	// pin --sk or seed DMSGPTY_SK. An explicit --sk / DMSGPTY_SK
	// always wins.
	ptyViaVisor bool
	// ptyScheme pins the visor-side dialer choice for the exec
	// (forwarded to the visor RPC as DmsgPtyExecArgs.Scheme).
	// Empty (default) uses the visor's MultiDialer chain (skynet
	// first, dmsg fallback). "dmsg" forces dmsg-only; "skynet"
	// forces skynet-only. Useful for unblocking debug when one
	// strategy in the chain hangs without honoring ctx.
	ptyScheme string
	// ptyTransport is the canonical unified transport selector shared
	// with the other remote-access commands: auto|dmsg|skynet|tcp.
	// It is the visible spelling of the legacy --scheme (exec) and the
	// --via direct-TCP path. Default "auto" preserves the historical
	// behavior (exec: the visor's MultiDialer chain; start: the local
	// dmsgpty-host proxy).
	ptyTransport string
	// ptyStandalone accepts the unified --standalone flag for vocabulary
	// parity. exec/start have no standalone-dmsg path today, so setting
	// it returns a clear error rather than silently doing nothing.
	ptyStandalone bool
	// ptyVisorKey is the canonical spelling of "borrow the local visor
	// SK for the noise handshake". The legacy opt-in --via-visor is a
	// hidden alias; --visor-key wins when both are set. Default false
	// matches exec/start's historical opt-in behavior.
	ptyVisorKey bool
)

// ptyTCPViaRE matches `tcp://<pk>@<host:port>` for the --via
// flag. Anchored so a typo doesn't silently fall through to a
// different scheme.
var ptyTCPViaRE = regexp.MustCompile(`^tcp://([a-f0-9]{66}|[a-z2-7]{53})@(.+)$`)

func init() {
	// pty command
	PtyCmd.AddCommand(
		ptyListCmd,
		ptyStartCmd,
		ptyExecCmd,
		ptyUICmd,
		ptyURLCmd,
	)

	// Flags for list command
	ptyListCmd.PersistentFlags().StringVarP(&ptyRpcAddr, "rpc", "", clirpc.DefaultRPCAddr, "RPC server address (env: "+clirpc.RPCAddrEnvVar+")")

	// Flags for start command
	ptyStartCmd.PersistentFlags().StringVarP(&ptyRpcAddr, "rpc", "", clirpc.DefaultRPCAddr, "RPC server address (env: "+clirpc.RPCAddrEnvVar+")")
	ptyStartCmd.PersistentFlags().StringVarP(&ptyPort, "port", "p", "22", "port of remote visor dmsgpty")
	ptyStartCmd.Flags().StringVar(&ptyVia, "via", "",
		"bypass local visor + dial remote dmsgpty-host's direct-TCP listener: tcp://<pk>@<host>:<port>")
	ptyStartCmd.Flags().VarP(&ptySK, "sk", "s",
		"local secret key for the --via direct-TCP path's noise handshake (random if unset; pin for stable whitelist authorization)")
	ptyStartCmd.Flags().BoolVar(&ptyViaVisor, "via-visor", false,
		"borrow local visor's secret key from "+visorconfig.SkywireConfig()+" for the --via noise handshake (--sk wins if set)")
	ptyStartCmd.Flags().StringVar(&ptyTransport, "transport", "auto",
		"transport: auto (the local visor tries skynet for 5s, then dmsg) | skynet | dmsg (both through the local visor) | tcp (direct-TCP, needs a host:port target)")
	ptyStartCmd.Flags().BoolVar(&ptyStandalone, "standalone", false,
		"connect to the dmsgpty host's own CLI socket (pty.cliaddr) instead of the visor RPC; needs access to that socket")
	ptyStartCmd.Flags().BoolVar(&ptyVisorKey, "visor-key", false,
		"borrow the local visor's SK from "+visorconfig.SkywireConfig()+" for the tcp noise handshake (default false: opt-in; --sk wins)")
	ptyStartCmd.Flags().StringVar(&ptyStartRemoteUser, "remote-user", "", ptyRemoteUserUsage)
	_ = ptyStartCmd.Flags().MarkHidden("via-visor") //nolint:errcheck

	// Flags for exec command
	ptyExecCmd.PersistentFlags().StringVarP(&ptyRpcAddr, "rpc", "", clirpc.DefaultRPCAddr, "RPC server address (env: "+clirpc.RPCAddrEnvVar+")")
	ptyExecCmd.PersistentFlags().StringVarP(&ptyPort, "port", "p", "22", "port of remote visor dmsgpty")
	ptyExecCmd.Flags().StringVarP(&ptyExecTimeout, "timeout", "t", "30s", "max command duration (e.g. 30s, 2m); host-side cap is 5m")
	ptyExecCmd.Flags().StringArrayVarP(&ptyExecEnv, "env", "e", nil, "extra env var KEY=VALUE; repeatable")
	ptyExecCmd.Flags().StringVar(&ptyExecRemoteUser, "remote-user", "", ptyRemoteUserUsage)
	ptyExecCmd.Flags().StringVar(&ptyVia, "via", "",
		"bypass local visor + dial remote dmsgpty-host's direct-TCP listener: tcp://<pk>@<host>:<port>")
	ptyExecCmd.Flags().VarP(&ptySK, "sk", "s",
		"local secret key for the --via direct-TCP path's noise handshake (random if unset; pin for stable whitelist authorization)")
	ptyExecCmd.Flags().BoolVar(&ptyViaVisor, "via-visor", false,
		"borrow local visor's secret key from "+visorconfig.SkywireConfig()+" for the --via noise handshake (--sk wins if set)")
	ptyExecCmd.Flags().StringVar(&ptyScheme, "scheme", "",
		"pin transport: \"dmsg\" (force dmsg only), \"skynet\" (force skynet only), or empty (default MultiDialer chain: skynet first, dmsg fallback)")
	ptyExecCmd.Flags().StringVar(&ptyTransport, "transport", "auto",
		"transport: auto (MultiDialer: skynet first, dmsg fallback) | dmsg | skynet (all via-visor) | tcp (direct-TCP, needs a host:port target)")
	ptyExecCmd.Flags().BoolVar(&ptyStandalone, "standalone", false,
		"(not supported for pty exec yet — accepted for vocabulary parity; errors if set)")
	ptyExecCmd.Flags().BoolVar(&ptyVisorKey, "visor-key", false,
		"borrow the local visor's SK from "+visorconfig.SkywireConfig()+" for the tcp noise handshake (default false: opt-in; --sk wins)")
	_ = ptyExecCmd.Flags().MarkHidden("scheme")    //nolint:errcheck
	_ = ptyExecCmd.Flags().MarkHidden("via-visor") //nolint:errcheck

	// Flags for ui command
	ptyUICmd.Flags().StringVarP(&ptyPath, "input", "i", "", "read from specified config file")
	ptyUICmd.Flags().BoolVarP(&ptyPkg, "pkg", "p", false, "read from "+visorconfig.SkywireConfig())
	ptyUICmd.Flags().StringVarP(&ptyPK, "visor", "v", "", "public key of visor to connect to")

	// Flags for url command
	ptyURLCmd.Flags().StringVarP(&ptyPath, "input", "i", "", "read from specified config file")
	ptyURLCmd.Flags().BoolVarP(&ptyPkg, "pkg", "p", false, "read from "+visorconfig.SkywireConfig())
	ptyURLCmd.Flags().StringVarP(&ptyPK, "visor", "v", "", "public key of visor to connect to")
}

// PtyCmd is the command for dmsgpty functionality
var PtyCmd = &cobra.Command{
	Use:   "pty",
	Short: "Interact with remote visors",
	Long:  "Commands for interacting with remote visors via dmsgpty",
}

var ptyListCmd = &cobra.Command{
	Use:   "list",
	Short: "List connected visors",
	Run: func(cmd *cobra.Command, _ []string) {
		remoteVisors, err := ptyRPCClient(cmd.Flags()).RemoteVisors()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("RPC connection failed; is skywire running?: %v", err))
		}

		var msg string
		for idx, pk := range remoteVisors {
			msg += fmt.Sprintf("%d. %s\n", idx+1, pk)
		}
		internal.PrintOutput(cmd.Flags(), remoteVisors, msg)
	},
}

var ptyStartCmd = &cobra.Command{
	Use:   "start <pk>",
	Short: "Start dmsgpty session",
	Long: `Start an interactive shell on a remote visor, given by its public key or by
name. A name is a contact (skywire cli contacts) or the hostname of a visor
attached to your hypervisor.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := ptyRemoteUserCheck(ptyStartRemoteUser); err != nil {
			return err
		}
		internal.CheckDirectViaScheme(cmd.Flags(), ptyVia, "a direct noise-TCP target (tcp://<pk>@host:port)")
		ctx, cancel := cmdutil.SignalContext(context.Background(), nil)
		defer cancel()

		clirpc.Addr = ptyRpcAddr
		useVisorKey := resolveVisorKeyBorrow(cmd, ptyVisorKey, ptyViaVisor)

		// Normalize the target. A tcp://<pk>@host:port positional or the
		// --via flag both select direct-TCP; dmsg://<pk> selects the
		// via-visor path. A bare <pk> uses --transport.
		via := ptyVia
		transportChanged := cmd.Flags().Changed("transport")
		targetScheme := ""
		if via == "" && len(args) >= 1 {
			target, err := clirpc.VisorTargetKeyed(cmd.Flags(), args[0])
			if err != nil {
				return err
			}
			args = append([]string{target}, args[1:]...)
			scheme, rest := internal.SplitTargetScheme(target)
			targetScheme = scheme
			switch scheme {
			case internal.TransportTCP:
				via = "tcp://" + rest
				args = args[1:] // drop the target; no positional command for start
			case internal.TransportDmsg, internal.TransportSkynet:
				args = append([]string{rest}, args[1:]...) // bare <pk> in args[0]
			}
		}
		resolveScheme := targetScheme
		if ptyVia != "" {
			resolveScheme = internal.TransportTCP
		}
		eff, err := internal.ResolveTransport(ptyTransport, transportChanged, resolveScheme)
		if err != nil {
			return fmt.Errorf("pty start: %w", err)
		}

		// Direct-TCP: --via flag or a tcp target.
		if via != "" || eff == internal.TransportTCP {
			if via == "" {
				return fmt.Errorf("pty start: --transport tcp needs a host:port target (tcp://<pk>@host:port or --via tcp://<pk>@host:port)")
			}
			rPK, addr, err := parseTCPVia(via)
			if err != nil {
				return err
			}
			myPK, mySK := resolveTCPIdentity(ptySK, useVisorKey)
			tcpCli := pty.DefaultCLI()
			tcpCli.RemoteUser = ptyStartRemoteUser
			return (&tcpCli).StartRemotePtyTCP(ctx, rPK, addr, myPK, mySK, pty.DefaultCmd)
		}

		// A remote user or a pinned transport needs the handshake done here,
		// over a stream the local visor bridges, rather than by its pty proxy.
		clirpc.Addr = ptyRpcAddr
		if ptyStartRemoteUser != "" || eff == internal.TransportSkynet || eff == internal.TransportDmsg {
			if len(args) < 1 {
				return fmt.Errorf("pty start: <pk> required")
			}
			if ptyStandalone {
				return fmt.Errorf("pty start: --remote-user and --transport %s go through the local visor; they take no --standalone", eff)
			}
			rPK := internal.ParsePK(cmd.Flags(), "pk", args[0])
			port, err := ptyPortParse(ptyPort)
			if err != nil {
				return err
			}
			conn, err := ptyBridgeDial(eff, rPK, port)
			if err != nil {
				return fmt.Errorf("pty start: %w", err)
			}
			userCli := pty.DefaultCLI()
			userCli.RemoteUser = ptyStartRemoteUser
			if err := userCli.StartRemotePtyConn(ctx, conn, pty.DefaultCmd); err != nil {
				return fmt.Errorf("pty start: %w (the local visor closes the stream when it cannot reach %s over %s)", err, rPK, eff)
			}
			return nil
		}

		// Auto: the visor's pty proxy tries skynet for up to 5 s, then dmsg.
		if len(args) < 1 {
			return fmt.Errorf("pty start: <pk> required (or use --via tcp://<pk>@<host:port>)")
		}
		cli := pty.DefaultCLI()
		addr := internal.ParsePK(cmd.Flags(), "pk", args[0])
		port, err := ptyPortParse(ptyPort)
		if err != nil {
			return err
		}
		// The default rides the visor RPC port, which needs no access to the
		// root-owned dmsgpty socket. --standalone keeps the socket path, for
		// a dmsgpty host that runs without a visor.
		if ptyStandalone {
			return cli.StartRemotePty(ctx, addr, port, pty.DefaultCmd)
		}
		cli.Dial = ptyVisorRPCDial
		err = cli.StartRemotePty(ctx, addr, port, pty.DefaultCmd)
		if err != nil && strings.Contains(err.Error(), "rejected") {
			return fmt.Errorf("pty start: %w (either %s's whitelist does not allow this visor, or it is this visor's own key, which needs pty.allow_rpc_exec=true or --standalone)", err, addr)
		}
		return err
	},
}

// ptyVisorRPCDial opens a pty proxy connection on the visor RPC port.
func ptyVisorRPCDial() (net.Conn, error) {
	conn, err := vnet.DialTimeout("tcp", ptyRpcAddr, 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("RPC connection failed; is skywire running?: %w", err)
	}
	if _, err := conn.Write([]byte(pty.VisorRPCMagic)); err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, err
	}
	return conn, nil
}

var ptyExecCmd = &cobra.Command{
	Use:   "exec <pk> <command> [args...]",
	Short: "Run a one-shot command on a remote visor (no TTY)",
	Long: `Runs a single command on the remote visor identified by <pk>, captures
stdout/stderr/exit-code, and prints them locally. Same dmsgpty whitelist
gates this as the interactive shell command (` + "`cli pty start`" + `).

Use when scripting against a remote visor — the interactive shell needs
a real TTY which pipes/CI runners don't have. Output is captured in full
(up to 16 MiB stdout + 16 MiB stderr, host-side cap), so favor commands
that produce bounded output (status / config / log slices) over streaming
ones — use ` + "`start`" + ` for those.

Examples:
  skywire cli pty exec <pk> -- systemctl status skywire-update.timer
  skywire cli pty exec <pk> --timeout 10s -- journalctl -u skywire --since '5 min ago'
  skywire cli pty exec <pk> -- /bin/sh -c 'cat /etc/systemd/system/skywire-update.service'

The local CLI exit code mirrors the remote command's exit code (0 on
success, the remote's exit code on non-zero exit, 124 on timeout, 1 on
RPC-layer failure). stdout flows to local stdout, stderr to local stderr.

Transport (--transport, default auto):
  auto    the visor's MultiDialer chain (skynet first, dmsg fallback).
  dmsg    force via-visor dmsg.
  skynet  force via-visor skynet.
  tcp     direct noise-TCP; needs a host:port target (--via or a
          tcp://<pk>@host:port positional). The local visor dials it
          as itself, so the remote whitelist sees the visor's key. With
          --sk, DMSGPTY_SK, --visor-key or --via-visor this CLI dials it
          instead, which also works while the visor is down.
--standalone is not supported here (no standalone-dmsg exec path yet).

Target grammar — in addition to the bare <pk>:
  dmsg://<pk>              select dmsg    (== --transport dmsg)
  skynet://<pk>            select skynet  (== --transport skynet)
  tcp://<pk>@host:port     select direct-TCP (command follows the target)
A name works in place of <pk>: a contact (skywire cli contacts) or the hostname
of a visor attached to your hypervisor, e.g. skywire cli pty exec prod02 -- uptime
A target scheme that disagrees with an explicit --transport errors.`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := ptyRemoteUserCheck(ptyExecRemoteUser); err != nil {
			return err
		}
		clirpc.Addr = ptyRpcAddr
		internal.CheckDirectViaScheme(cmd.Flags(), ptyVia, "a direct noise-TCP target (tcp://<pk>@host:port)")
		timeout, err := time.ParseDuration(ptyExecTimeout)
		if err != nil {
			return fmt.Errorf("--timeout %q: %w", ptyExecTimeout, err)
		}
		ctx, cancel := cmdutil.SignalContext(context.Background(), nil)
		defer cancel()

		if ptyStandalone {
			return fmt.Errorf("pty exec: --standalone not supported yet (no standalone-dmsg exec path); use --transport dmsg|skynet for the via-visor path or --transport tcp / --via for direct-TCP")
		}
		useVisorKey := resolveVisorKeyBorrow(cmd, ptyVisorKey, ptyViaVisor)

		// The legacy --scheme is the hidden alias of --transport. When
		// only --scheme is set, fold it into --transport so the rest of
		// the resolution has a single source of truth.
		transportChanged := cmd.Flags().Changed("transport")
		if !transportChanged && cmd.Flags().Changed("scheme") {
			switch ptyScheme {
			case "":
				ptyTransport = internal.TransportAuto
			case "dmsg":
				ptyTransport = internal.TransportDmsg
			case "skynet":
				ptyTransport = internal.TransportSkynet
			default:
				return fmt.Errorf("pty exec: bad --scheme %q (want dmsg|skynet or empty)", ptyScheme)
			}
			transportChanged = true
		}

		// Normalize the target. A tcp://<pk>@host:port positional or the
		// --via flag both select direct-TCP; dmsg://<pk> / skynet://<pk>
		// select the via-visor scheme. A bare <pk> uses --transport.
		via := ptyVia
		targetScheme := ""
		if via == "" && len(args) >= 1 {
			target, err := clirpc.VisorTargetKeyed(cmd.Flags(), args[0])
			if err != nil {
				return err
			}
			args = append([]string{target}, args[1:]...)
			scheme, rest := internal.SplitTargetScheme(target)
			targetScheme = scheme
			switch scheme {
			case internal.TransportTCP:
				via = "tcp://" + rest
				args = args[1:] // drop the target; command starts at args[0]
			case internal.TransportDmsg, internal.TransportSkynet:
				args = append([]string{rest}, args[1:]...) // bare <pk> in args[0]
			}
		}
		resolveScheme := targetScheme
		if ptyVia != "" {
			resolveScheme = internal.TransportTCP
		}
		eff, err := internal.ResolveTransport(ptyTransport, transportChanged, resolveScheme)
		if err != nil {
			return fmt.Errorf("pty exec: %w", err)
		}

		// Direct-TCP: --via flag or a tcp target. pk is in the URL, so
		// args are just `<command> [args...]`.
		tcpAddr := ""
		if via != "" || eff == internal.TransportTCP {
			if via == "" {
				return fmt.Errorf("pty exec: --transport tcp needs a host:port target (tcp://<pk>@host:port or --via tcp://<pk>@host:port)")
			}
			if len(args) < 1 {
				return fmt.Errorf("pty exec --via: <command> required")
			}
			rPK, addr, err := parseTCPVia(via)
			if err != nil {
				return err
			}
			// With no identity given, the local visor dials as itself, so
			// a remote whitelist holding the visor's key lets this in
			// without reading the visor's config.
			if !tcpIdentityGiven(cmd) {
				tcpAddr = addr
				args = append([]string{rPK.Hex()}, args...)
			}
		}
		if via != "" && tcpAddr == "" {
			rPK, addr, err := parseTCPVia(via)
			if err != nil {
				return err
			}
			myPK, mySK := resolveTCPIdentity(ptySK, useVisorKey)
			name := args[0]
			var cmdArgs []string
			if len(args) > 1 {
				cmdArgs = args[1:]
			}
			tcpCli := pty.DefaultCLI()
			tcpCli.RemoteUser = ptyExecRemoteUser
			resp, err := (&tcpCli).ExecRemoteTCP(ctx, rPK, addr, myPK, mySK, name, cmdArgs, ptyExecEnv, nil, timeout)
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "exec: %v\n", err) //nolint:errcheck
				cmdutil.Exit(1)
			}
			reportExecResult(cmd, resp)
			return nil
		}

		// via-visor path (visor RPC DmsgPtyExec). eff maps onto the RPC
		// Scheme: auto -> "" (MultiDialer), dmsg -> "dmsg", skynet ->
		// "skynet".
		scheme := ""
		switch eff {
		case internal.TransportAuto:
			scheme = ""
		case internal.TransportDmsg:
			scheme = "dmsg"
		case internal.TransportSkynet:
			scheme = "skynet"
		}
		if tcpAddr != "" {
			scheme = "tcp"
			if _, p, err := net.SplitHostPort(tcpAddr); err == nil {
				ptyPort = p
			}
		}

		if len(args) < 2 {
			return fmt.Errorf("pty exec: <pk> <command> required (or use --via tcp://<pk>@<host:port>)")
		}
		// net/rpc's synchronous Call doesn't honor ctx, so wire SIGINT
		// to a hard exit. The visor side bounds its own dial budget
		// (api_services.go DmsgPtyExec) so a leaked goroutine there
		// drains within ~15s + the user's --timeout; without this
		// goroutine, an unresponsive dial would leave the CLI process
		// hung past Ctrl-C with no way for the user to recover except
		// SIGKILL — combined with `timeout(1)` wrappers that send only
		// SIGTERM, the process would leak indefinitely.
		// finished distinguishes "this command returned" from "a signal
		// arrived". ctx here is a SignalContext, so ctx.Done() closes for
		// BOTH — including the `defer cancel()` above on a perfectly normal
		// return. Without this flag the watcher woke on every successful run
		// and raced the process's own exit: measured 2 of 5 trivial `echo ok`
		// execs reporting "exec: interrupted" and exiting 130 at ~0.6s, after
		// reportExecResult had already written the real output. Scripted
		// callers then read that line as the result and saw healthy hosts as
		// unreachable.
		//
		// Registered AFTER `defer cancel()`, so defer LIFO runs it BEFORE
		// cancel: by the time cancel() closes Done, finished is already true,
		// and the store happens-before the close which happens-before the
		// watcher's receive. A real signal still finds finished false.
		var finished atomic.Bool
		defer finished.Store(true)
		go execInterruptWatch(ctx, &finished, cmd.ErrOrStderr(), os.Exit)
		addr := internal.ParsePK(cmd.Flags(), "pk", args[0])
		port, err := ptyPortParse(ptyPort)
		if err != nil {
			return err
		}
		name := args[1]
		var cmdArgs []string
		if len(args) > 2 {
			cmdArgs = args[2:]
		}

		// Route through the visor RPC instead of the dmsgpty-host's
		// own CLI listener. The visor exposes DmsgPtyExec as a
		// first-class RPC method (see pkg/visor/rpc_visor.go), which
		// drives Host.ExecRemote directly. This makes the integrated
		// CLI follow whatever the visor RPC is configured at and
		// removes the unix-socket-permission gate that the standalone
		// dmsgpty-cli still hits.
		if ptyExecRemoteUser != "" {
			if tcpAddr != "" {
				return fmt.Errorf("pty exec: --remote-user does not work with a tcp transport dialed by the visor; use --via tcp://<pk>@<host:port> --visor-key")
			}
			conn, err := ptyBridgeDial(eff, addr, port)
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "exec: %v\n", err) //nolint:errcheck
				cmdutil.Exit(1)
			}
			userCli := pty.DefaultCLI()
			userCli.RemoteUser = ptyExecRemoteUser
			resp, err := userCli.ExecRemoteConn(conn, &pty.CommandExecReq{Name: name, Arg: cmdArgs, Env: ptyExecEnv, TimeoutMS: timeout.Milliseconds()})
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "exec: %v\n", err) //nolint:errcheck
				cmdutil.Exit(1)
			}
			reportExecResult(cmd, resp)
			return nil
		}
		rpcCli := ptyRPCClient(cmd.Flags())
		resp, err := rpcCli.DmsgPtyExec(visorapi.DmsgPtyExecArgs{
			RemotePK:   addr,
			RemotePort: port,
			Req: pty.CommandExecReq{
				Name:      name,
				Arg:       cmdArgs,
				Env:       ptyExecEnv,
				TimeoutMS: timeout.Milliseconds(),
			},
			Scheme: scheme,
			Addr:   tcpAddr,
		})
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "exec: %v\n", err) //nolint:errcheck
			cmdutil.Exit(1)
		}
		reportExecResult(cmd, resp)
		return nil
	},
}

// reportExecResult renders a CommandExecResult to the caller's
// stdout/stderr and exits with the matching code. Mirrors the
// inline rendering the dmsg-overlay path used pre-refactor; lifted
// here so the --via tcp path can share the same surface. Returns
// only on a clean (exit 0, not truncated, not timed out) completion
// — other shapes call os.Exit directly to surface the right exit
// code to the caller's shell.
func reportExecResult(cmd *cobra.Command, resp *pty.CommandExecResult) {
	if len(resp.Stdout) > 0 {
		_, _ = cmd.OutOrStdout().Write(resp.Stdout) //nolint:errcheck
	}
	if len(resp.Stderr) > 0 {
		_, _ = cmd.ErrOrStderr().Write(resp.Stderr) //nolint:errcheck
	}
	if resp.StdoutTruncated {
		fmt.Fprintf(cmd.ErrOrStderr(), "[stdout truncated at 16MiB]\n") //nolint:errcheck
	}
	if resp.StderrTruncated {
		fmt.Fprintf(cmd.ErrOrStderr(), "[stderr truncated at 16MiB]\n") //nolint:errcheck
	}
	if resp.TimedOut {
		fmt.Fprintf(cmd.ErrOrStderr(), "[timed out after %dms]\n", resp.DurationMS) //nolint:errcheck
		cmdutil.Exit(124)
	}
	if resp.ExitCode != 0 {
		cmdutil.Exit(resp.ExitCode)
	}
}

// resolveVisorKeyBorrow decides whether to borrow the local visor's SK
// for the direct-TCP noise handshake. The canonical --visor-key wins
// when explicitly set; the legacy opt-in --via-visor is honored only
// when --visor-key was not set. When neither is set the historical
// default holds: exec/start do NOT borrow (they were opt-in).
// tcpIdentityGiven reports whether the caller chose the identity for a direct
// TCP dial. Without one, the local visor dials as itself.
func tcpIdentityGiven(cmd *cobra.Command) bool {
	f := cmd.Flags()
	return f.Changed("sk") || f.Changed("visor-key") || f.Changed("via-visor") || cmdutil.Getenv("DMSGPTY_SK") != ""
}

func resolveVisorKeyBorrow(cmd *cobra.Command, visorKey, viaVisor bool) bool {
	if cmd.Flags().Changed("visor-key") {
		return visorKey
	}
	if cmd.Flags().Changed("via-visor") {
		return viaVisor
	}
	return false
}

// parseTCPVia splits a `tcp://<pk>@<host:port>` URL into the pinned
// remote PK and the dial-target address. The PK is hex or the base32
// label; the address is passed through to
// net.Dial verbatim so any net.Dial-acceptable form (host:port,
// [v6]:port, etc.) works.
func parseTCPVia(via string) (cipher.PubKey, string, error) {
	m := ptyTCPViaRE.FindStringSubmatch(via)
	if m == nil {
		return cipher.PubKey{}, "", fmt.Errorf("pty: --via %q must be tcp://<pk>@<host:port>", via)
	}
	var pk cipher.PubKey
	if err := pk.Set(m[1]); err != nil {
		return cipher.PubKey{}, "", fmt.Errorf("pty: --via remote PK invalid: %w", err)
	}
	return pk, m[2], nil
}

// resolveTCPIdentity returns the (PK, SK) used as the local
// identity in the --via tcp noise handshake. Resolution order:
//
//  1. skFlag (--sk) if non-zero, OR DMSGPTY_SK env if non-empty.
//     Explicit identity always wins.
//  2. --via-visor: read skywire.json and use the visor's SK. The
//     visor's PK is typically already on remote whitelists, so
//     this is the zero-config convenience path for operators
//     running CLI alongside a visor.
//  3. Fresh ephemeral keypair. Whitelist-pinned remotes will
//     reject it; useful for testing against open-whitelist hosts
//     or proving connectivity.
//
// Fatal-exits with a helpful message on a malformed identity
// source — the caller can't proceed without a valid keypair.
//
// useVisorKey is the resolved decision (see resolveVisorKeyBorrow)
// about whether to borrow the local visor's SK; it replaces the direct
// read of the legacy --via-visor flag so the canonical --visor-key can
// drive it.
func resolveTCPIdentity(skFlag cipher.SecKey, useVisorKey bool) (cipher.PubKey, cipher.SecKey) {
	var zero cipher.SecKey
	sk := skFlag
	if sk == zero {
		if env := cmdutil.Getenv("DMSGPTY_SK"); env != "" {
			_ = sk.Set(env) //nolint:errcheck,gosec
		}
	}
	if sk == zero && useVisorKey {
		confPath := visorconfig.SkywireConfig()
		conf, err := visorconfig.ReadFile(confPath)
		if err != nil {
			cmdutil.Eprintf("pty --visor-key: read %s: %v\n", confPath, err) //nolint:errcheck
			cmdutil.Exit(1)
		}
		if conf.SK == zero {
			cmdutil.Eprintf("pty --visor-key: visor config %s has empty SK\n", confPath) //nolint:errcheck
			cmdutil.Exit(1)
		}
		sk = conf.SK
	}
	if sk == zero {
		pk, fresh := cipher.GenerateKeyPair()
		return pk, fresh
	}
	pk, err := sk.PubKey()
	if err != nil {
		// SecKey.Set already validated the SK shape; PubKey derivation
		// is deterministic. Treat unexpected failure as fatal — the
		// caller can't proceed without a valid identity.
		cmdutil.Eprintf("pty --via: failed to derive PK from --sk: %v\n", err) //nolint:errcheck
		cmdutil.Exit(1)
	}
	return pk, sk
}

var ptyUICmd = &cobra.Command{
	Use:   "ui",
	Short: "Open dmsgpty UI in default browser",
	Run: func(cmd *cobra.Command, _ []string) {
		if ptyPK == "" {
			if ptyPkg {
				ptyPath = visorconfig.SkywireConfig()
			}
			if ptyPath != "" {
				conf, err := visorconfig.ReadFile(ptyPath)
				if err != nil {
					cmdutil.Fatal("Failed to read in config file:", err)
				}
				ptyURL = fmt.Sprintf("http://127.0.0.1:8000/pty/%s", conf.PK.Hex())
			} else {
				client := ptyRPCClient(cmd.Flags())
				overview, err := client.Overview()
				if err != nil {
					cmdutil.Fatal("Failed to connect; is skywire running?\n", err)
				}
				ptyURL = fmt.Sprintf("http://127.0.0.1:8000/pty/%s", overview.PubKey.Hex())
			}
		} else {
			ptyURL = fmt.Sprintf("http://127.0.0.1:8000/pty/%s", ptyPK)
		}
		if err := webbrowser.Open(ptyURL); err != nil {
			cmdutil.Fatal("Failed to open dmsgpty UI in browser:", err)
		}
	},
}

var ptyURLCmd = &cobra.Command{
	Use:   "url",
	Short: "Show dmsgpty UI URL",
	Run: func(cmd *cobra.Command, _ []string) {
		if ptyPK == "" {
			if ptyPkg {
				ptyPath = visorconfig.SkywireConfig()
			}
			if ptyPath != "" {
				conf, err := visorconfig.ReadFile(ptyPath)
				if err != nil {
					internal.Catch(cmd.Flags(), fmt.Errorf("Failed to read in config file: %v", err))
				}
				ptyURL = fmt.Sprintf("http://127.0.0.1:8000/pty/%s", conf.PK.Hex())
			} else {
				client := ptyRPCClient(cmd.Flags())
				overview, err := client.Overview()
				if err != nil {
					internal.Catch(cmd.Flags(), fmt.Errorf("Failed to connect; is skywire running?: %v", err))
				}
				ptyURL = fmt.Sprintf("http://127.0.0.1:8000/pty/%s", overview.PubKey.Hex())
			}
		} else {
			ptyURL = fmt.Sprintf("http://127.0.0.1:8000/pty/%s", ptyPK)
		}

		output := struct {
			URL string `json:"url"`
		}{
			URL: ptyURL,
		}

		internal.PrintOutput(cmd.Flags(), output, fmt.Sprintln(ptyURL))
	},
}

func ptyRPCClient(cmdFlags *pflag.FlagSet) visorapi.API {
	const rpcDialTimeout = time.Second * 5
	conn, err := vnet.DialTimeout("tcp", ptyRpcAddr, rpcDialTimeout)
	if err != nil {
		internal.PrintFatalError(cmdFlags, fmt.Errorf("RPC connection failed; is skywire running?: %v", err))
	}
	return visorapi.NewRPCClient(ptyLogger, conn, visorapi.RPCPrefix, 0)
}

// execInterruptWatch reports an interrupted `pty exec` and exits 130 — but ONLY
// when the cancellation came from a signal. It is split out of the command so
// both outcomes are testable without running the command or exiting the test
// binary; exit is os.Exit in production.
//
// The distinction matters because ctx is a cmdutil.SignalContext: its Done
// channel closes on the command's own deferred cancel just as readily as on
// SIGINT, and the success path reaches that cancel on every clean run.
func execInterruptWatch(ctx context.Context, finished *atomic.Bool, w io.Writer, exit func(int)) {
	<-ctx.Done()
	if finished.Load() {
		return
	}
	fmt.Fprintln(w, "exec: interrupted") //nolint:errcheck
	exit(130)
}

// ptyPortParse reads --port. A bad value would otherwise dial port 0.
func ptyPortParse(s string) (uint16, error) {
	port, err := strconv.ParseUint(s, 10, 16)
	if err != nil || port == 0 {
		return 0, fmt.Errorf("invalid --port %q (want 1 to 65535)", s)
	}
	return uint16(port), nil
}
