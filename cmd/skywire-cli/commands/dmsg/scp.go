// Package clidmsg cmd/skywire-cli/commands/dmsg/scp.go c4-vis-cli
// `skywire cli scp` subcommand. Drives the dmsgscp client
// against either a peer's dmsgscp Host or the local visor's
// (loopback over its own dmsg PK).
//
// Direction is inferred from which argument carries a `PK:`
// prefix. The PK is 66 hex chars — long enough that the regex
// can't false-match a normal filename.
package clidmsg

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgscp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// scpPKPathRe matches a `PK:path` argument. The PK is 66 hex characters
// or the 53 character base32 label. The path captures
// everything after the colon (may be empty if the caller intends
// the rootDir itself, though our Host won't currently accept that).
var scpPKPathRe = regexp.MustCompile(`^([a-f0-9]{66}|[a-z2-7]{53}):(.*)$`)

var (
	scpPort       uint16
	scpTimeout    time.Duration
	scpTransport  string
	scpStandalone bool
	scpVisorKey   bool
	scpAsk        bool
	scpRecursive  bool
)

// scpTransportAuto is the default for --transport: try the local
// visor's VisorSCP RPC first (works for both dmsg and skynet) and
// fall back to a standalone-dmsg dial when no visor is reachable.
const (
	scpTransportAuto   = "auto"
	scpTransportDmsg   = "dmsg"
	scpTransportSkynet = "skynet"
)

func scpFlagsAdd(scpCmd *cobra.Command) {
	scpCmd.Flags().SortFlags = false
	scpCmd.Flags().VarP(&sk, "sk", "s",
		"secret key for the standalone dmsg client (random if unset)")
	scpCmd.Flags().Uint16VarP(&scpPort, "port", "p", dmsgscp.DefaultPort,
		"remote dmsg port for the dmsgscp host")
	scpCmd.Flags().DurationVarP(&scpTimeout, "timeout", "t", 60*time.Second,
		"no-progress (idle) timeout: the transfer aborts only after this long with ZERO bytes moving — a progressing transfer of any size never times out (the payload is not capped by total duration)")
	scpCmd.Flags().StringVar(&scpTransport, "transport", scpTransportAuto,
		"transport: auto (the local visor tries skynet for 5s, then dmsg; standalone dmsg without a visor) | dmsg | skynet | tcp (not supported yet)")
	scpCmd.Flags().BoolVarP(&scpRecursive, "recursive", "r", false,
		"copy folders with all that is in them")
	scpCmd.Flags().BoolVarP(&scpAsk, "interactive", "i", false,
		"ask before a download replaces a file")
	scpCmd.Flags().BoolVar(&scpStandalone, "standalone", false,
		"force the standalone-dmsg client path (skip the visor RPC); needs --sk for a stable identity")
	scpCmd.Flags().BoolVar(&scpVisorKey, "visor-key", true,
		"via-visor transports run under the visor's own identity; standalone uses --sk (see help)")
	scpCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr,
		"local visor RPC server address (env: SKYWIRE_RPC). Used for skynet / auto transports.")
	scpCmd.Flags().StringVarP(&logLvl, "loglvl", "l", "fatal",
		"[ debug | warn | error | fatal | panic | trace | info ]")
	if env := os.Getenv("DMSG_SK"); env != "" {
		sk.Set(env) //nolint:errcheck,gosec
	}
}

// ScpCmd is `skywire cli scp`. scpDmsgCmd is its older name, `skywire cli dmsg scp`.
var (
	ScpCmd     = scpCmdBuild("Copy files and folders between this host and a remote visor")
	scpDmsgCmd = scpCmdBuild("Copy files to or from a visor (same as `cli scp`)")
)

func scpCmdBuild(short string) *cobra.Command {
	return &cobra.Command{
		Use:   "scp <src>... <dst>",
		Short: short,
		Long: `scp — copy files and folders between this machine and a remote
visor. Either the sources or <dst> must start with the visor, as
` + "`<pk>:path`" + ` or ` + "`<name>:path`" + `. A name is a contact (skywire cli contacts)
or the hostname of a visor attached to your hypervisor. Write ./ before a
local file name that has a colon.

Examples:
  skywire cli scp ./local.bin <pk>:remote.bin       (upload)
  skywire cli scp <pk>:remote.bin ./local.bin       (download)
  skywire cli scp ./local.bin prod02:remote.bin     (by name)
  skywire cli scp a.txt b.txt prod02:notes          (several files)
  skywire cli scp 'prod02:logs/*.log' .             (wildcard)
  skywire cli scp -r ./photos prod02:               (folder)

<dst> is the name of the copy. It is a folder to copy into when it exists as
one, ends with a slash, or there is more than one thing to copy, and is made
when it is missing. A source that ends with /. means what is in the folder.

Put quotes around a remote wildcard, so your own shell leaves it alone. As in a
shell, * does not match names that start with a dot. -r leaves out links to
folders and names them. Remote wildcards and remote folders need 1.3.139 or
newer on the other visor.

The remote path is interpreted relative to the host's configured
rootDir — absolute paths and ` + "`..`" + ` are rejected by the wire
parser. No size cap — large transfers stream through the underlying
transport without buffering the whole payload in memory.

Transport selection (--transport):
  - auto    (default) the local visor's VisorSCP RPC tries skynet
            first and uses dmsg when no skynet route comes up within
            5 seconds. Falls back to standalone dmsg when no visor is
            reachable on --rpc.
  - dmsg    standalone dmsg path — the CLI bootstraps its own
            dmsg.Client and dials peer:port directly. Works without
            a local visor.
  - skynet  routes the transfer over the skywire router via the
            visor's VisorSCP RPC. Requires a local visor with
            appnet TypeSkynet registered.
  - tcp     not supported yet (there is no dmsgscp TCP host); asking
            for it errors rather than silently falling back.

--standalone forces the standalone-dmsg client path (same as
--transport dmsg, but explicit) even when a local visor is reachable.

Target grammar — the PK-bearing arg may also carry a scheme, which
selects the transport (and must agree with an explicit --transport):
  skywire cli scp ./f skynet://<pk>:remote.bin   (upload over skynet)
  skywire cli scp dmsg://<pk>:remote.bin ./f     (download over dmsg)
A bare <pk>:path keeps using --transport.

Identity: --sk gives the standalone dmsg client a stable PK so the
host's whitelist can authorize it. Without --sk you get a fresh
random PK each invocation and the host will reject you unless its
whitelist has been wide-opened. Identity only matters for the
standalone dmsg path; the VisorSCP RPC uses the visor's own PK.

In a terminal, the percent, speed and time left show while it copies.

A copy replaces a file of the same name. With -i the download of a single file
asks first.

Ctrl-C stops the copy, also when the visor does the copying. An
interrupted download leaves no partial file.`,
		Args:                  cobra.MinimumNArgs(2),
		SilenceErrors:         true,
		SilenceUsage:          true,
		DisableSuggestions:    true,
		DisableFlagsInUseLine: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			log := logging.MustGetLogger("dmsg-scp")
			if logLvl != "" {
				if lvl, err := logging.LevelFromString(logLvl); err == nil {
					logging.SetLevel(lvl)
				}
			}

			// A `<scheme>://` prefix may ride on whichever arg carries the
			// PK (e.g. skynet://<pk>:remote.bin). Strip it before classify;
			// the scheme selects the transport (subject to --transport
			// precedence). A bare <pk>:path is untouched.
			last := len(args) - 1
			sources, dst, err := scpArgsKeyed(args[:last], args[last], visorKeyLookup(cmd.Flags()))
			if err != nil {
				return err
			}
			asked, err := scpCopyParse(sources, dst)
			if err != nil {
				return err
			}
			tree := asked.treeNeeded(scpRecursive)
			direction, peerPK := asked.direction, asked.peerPK
			var localPath, remotePath string // of a single file
			if direction == scpDirDownload {
				remotePath = asked.sources[0]
				localPath = dmsgscp.DownloadPath(remotePath, asked.dst)
			} else {
				localPath = asked.sources[0]
				remotePath = dmsgscp.UploadPath(localPath, asked.dst)
			}
			if scpAsk && tree {
				return errors.New("scp: --interactive works for a single file only")
			}
			if scpAsk {
				replace, err := scpReplaceAsk(direction, localPath)
				if err != nil {
					return err
				}
				if !replace {
					cmdutil.Eprintln("not copied")
					return nil
				}
			}

			eff, err := internal.ResolveTransport(scpTransport, cmd.Flags().Changed("transport"), asked.scheme)
			if err != nil {
				return fmt.Errorf("scp: %w", err)
			}

			switch eff {
			case scpTransportAuto, scpTransportDmsg, scpTransportSkynet:
			case internal.TransportTCP:
				return fmt.Errorf("scp: --transport tcp not supported yet (no dmsgscp TCP host); use dmsg|skynet|auto")
			default:
				return fmt.Errorf("scp: bad --transport %q (want auto|dmsg|skynet)", eff)
			}

			// The standalone-dmsg path is taken explicitly via --standalone
			// or implicitly via --transport dmsg; auto (without --standalone)
			// prefers the visor RPC and only falls back to standalone.
			standalonePath := scpStandalone || eff == scpTransportDmsg

			// --visor-key is honest about scp's identity model: via-visor
			// transports run under the visor's own key; the standalone dmsg
			// path uses --sk (a second client on the visor's PK would collide
			// in dmsg discovery). Only act when the user set it explicitly.
			if cmd.Flags().Changed("visor-key") {
				if scpVisorKey && standalonePath {
					return fmt.Errorf("scp: --standalone / --transport dmsg cannot borrow the visor key (dmsg discovery collision); it uses --sk / a random identity")
				}
				if !scpVisorKey && !standalonePath {
					return fmt.Errorf("scp: --visor-key=false has no effect on the via-visor transports; use --standalone --sk <sk> for a separate identity")
				}
			}

			// Skynet path requires the visor (CLI has no appnet runtime) and
			// has no standalone form.
			if eff == scpTransportSkynet {
				if scpStandalone {
					return fmt.Errorf("scp: --standalone is dmsg-only; skynet requires the local visor")
				}
				if tree {
					return scpTreeVisor(cmd, visorapi.VisorSCPTransportSkynet, asked)
				}
				return runVisorSCP(visorapi.VisorSCPTransportSkynet, peerPK, direction, localPath, remotePath, cmd)
			}

			// Auto path (without --standalone): try the visor's RPC first.
			// The visor's own PK is stable + already on the peer's whitelist,
			// so we save the operator from threading --sk. Fall back to
			// standalone dmsg when --rpc is unreachable (typical for an
			// operator running the CLI on a host without a local visor).
			if eff == scpTransportAuto && !scpStandalone {
				var err error
				if tree {
					err = scpTreeVisor(cmd, visorapi.VisorSCPTransportAuto, asked)
				} else {
					err = runVisorSCP(visorapi.VisorSCPTransportAuto, peerPK, direction, localPath, remotePath, cmd)
				}
				if visorLacksAuto(err) {
					err = runVisorSCP(visorapi.VisorSCPTransportDmsg, peerPK, direction, localPath, remotePath, cmd)
				}
				if err == nil {
					return nil
				}
				if !visorUnreachable(err) {
					// The visor answered, so its key is the one the peer whitelists.
					// A throwaway key would only be refused, and would hide this error.
					return err
				}
				log.WithError(err).Debug("No visor on --rpc; falling back to standalone dmsg")
			}

			// Standalone dmsg path — the CLI bootstraps its own
			// dmsg.Client and dials peer:port directly.
			// The signal context is long-lived (no total deadline): the dmsg client
			// bootstrapped below rides it, and capping it would cap the whole
			// transfer. Dial gets its own bounded context; the payload is governed by
			// the client's idle (no-progress) timeout, so a large but progressing
			// transfer is never cut off.
			ctx, cancel := cmdutil.SignalContext(context.Background(), log)
			defer cancel()

			myPK, mySK := resolveChatIdentity(sk)
			if !cmd.Flags().Changed("sk") && os.Getenv("DMSG_SK") == "" {
				cmdutil.Eprintf("WARN: ephemeral identity. Your PK is %s — the host's whitelist must accept this PK or the transfer will be rejected. Use --sk / DMSG_SK= for a stable identity.\n\n",
					myPK)
			}

			dmsgC, closeDmsg, err := startDmsgClient(ctx, log, myPK, mySK)
			if err != nil {
				return fmt.Errorf("dmsg client: %w", err)
			}
			defer closeDmsg()

			if tree {
				return scpTreeStandalone(ctx, dmsgC, asked)
			}

			dialCtx, dialCancel := context.WithTimeout(ctx, scpTimeout)
			c, err := dmsgscp.Dial(dialCtx, dmsgC, peerPK, scpPort)
			dialCancel()
			if err != nil {
				return err
			}
			defer c.Close() //nolint:errcheck
			c.SetIdleTimeout(scpTimeout)
			defer c.CloseOnDone(ctx)()
			stopProgress := scpProgressStart(func() (dmsgscp.TreeProgress, error) {
				copied, size := c.Progress()
				return dmsgscp.TreeProgress{Copied: copied, Size: size}, nil
			})

			switch direction {
			case scpDirDownload:
				err := c.Download(remotePath, localPath)
				stopProgress()
				if err != nil {
					return err
				}
				cmdutil.Eprintf("downloaded %s:%s -> %s\n", peerPK, remotePath, localPath)
			case scpDirUpload:
				err := c.Upload(localPath, remotePath)
				stopProgress()
				if err != nil {
					return err
				}
				cmdutil.Eprintf("uploaded %s -> %s:%s\n", localPath, peerPK, remotePath)
			}
			return nil
		},
	}
}

// runVisorSCP delegates the transfer to the local visor via the
// VisorSCP RPC. The visor opens the stream over the chosen
// transport (dmsg or skynet) and runs the dmsgscp protocol entirely
// inside its own process — bytes never traverse the CLI, only the
// initial request + completion ack go over the local RPC channel.
//
// LocalPath is normalized to an absolute path before sending so the
// visor (which doesn't share the CLI's cwd) reads/writes the
// expected file.
// errVisorUnreachable marks a VisorSCP failure where no visor answered on --rpc,
// the only case in which auto falls back to the standalone dmsg path.
var errVisorUnreachable = errors.New("no visor on --rpc")

func visorUnreachable(err error) bool { return errors.Is(err, errVisorUnreachable) }

// visorLacksAuto reports an older visor that refused the auto transport.
func visorLacksAuto(err error) bool {
	return err != nil && strings.Contains(err.Error(), `bad transport "auto"`)
}

func runVisorSCP(transport string, peerPK cipher.PubKey, direction scpDirection, localPath, remotePath string, cmd *cobra.Command) error {
	abs, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("VisorSCP: resolve local path: %w", err)
	}
	dir := visorapi.VisorSCPUpload
	if direction == scpDirDownload {
		dir = visorapi.VisorSCPDownload
	}
	req := visorapi.VisorSCPRequest{
		ID:         rand.Text(),
		RemotePK:   peerPK,
		Port:       scpPort,
		Direction:  dir,
		LocalPath:  abs,
		RemotePath: remotePath,
		Transport:  transport,
		Timeout:    scpTimeout,
	}
	if err := visorSCPRun(cmd, req.ID, func(rc visorapi.API) error { return rc.VisorSCP(req) }); err != nil {
		return fmt.Errorf("VisorSCP (%s): %w", transport, err)
	}
	switch direction {
	case scpDirDownload:
		cmdutil.Eprintf("downloaded %s:%s -> %s (via visor %s)\n", peerPK, remotePath, abs, transport)
	case scpDirUpload:
		cmdutil.Eprintf("uploaded %s -> %s:%s (via visor %s)\n", abs, peerPK, remotePath, transport)
	}
	return nil
}

// scpCancelWait is how long an interrupted copy may take to end in the visor.
const scpCancelWait = 5 * time.Second

// visorSCPInterruptible runs the copy id in the visor and, when ctx ends first,
// tells the visor to stop it.
func visorSCPInterruptible(ctx context.Context, id string, run func() error, stop func(id string) error) error {
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	canceled := make(chan error, 1)
	go func() { canceled <- stop(id) }()
	timeout := time.After(scpCancelWait)
	for {
		select {
		case err := <-done:
			return err
		case err := <-canceled:
			if err != nil {
				return fmt.Errorf("the visor did not stop the copy and may still be copying: %w", err)
			}
			canceled = nil
		case <-timeout:
			return errors.New("the visor did not confirm that the copy stopped")
		}
	}
}

type scpDirection int

const (
	scpDirDownload scpDirection = iota
	scpDirUpload
)

// classifyArgs returns (direction, peerPK, remotePath, localPath).
// Exactly one of src/dst must carry a `PK:` prefix — both or
// neither is rejected.
func classifyArgs(src, dst string) (scpDirection, cipher.PubKey, string, string, error) {
	srcPK, srcPath, srcHasPK := splitPKPath(src)
	dstPK, dstPath, dstHasPK := splitPKPath(dst)

	switch {
	case srcHasPK && dstHasPK:
		return 0, cipher.PubKey{}, "", "",
			errors.New("scp: only one of <src>/<dst> may carry a PK: prefix")
	case !srcHasPK && !dstHasPK:
		return 0, cipher.PubKey{}, "", "",
			errors.New("scp: exactly one of <src>/<dst> must start with a visor, as <pk>:path or <name>:path")
	case srcHasPK:
		// PK on src = download.
		return scpDirDownload, srcPK, srcPath, dst, nil
	default:
		// PK on dst = upload.
		return scpDirUpload, dstPK, dstPath, src, nil
	}
}

// splitPKPath splits a `pkhex:path` argument. Returns (pk, path, true)
// on a match, or (_, _, false) if the argument is a plain local path.
// A leading `PK:` with the right shape is required — we don't fall
// back to "looks like a hex string" heuristics.
func splitPKPath(s string) (cipher.PubKey, string, bool) {
	m := scpPKPathRe.FindStringSubmatch(s)
	if m == nil {
		return cipher.PubKey{}, "", false
	}
	var pk cipher.PubKey
	if err := pk.Set(m[1]); err != nil {
		// PK validation failed — surface as "no match" rather than
		// erroring here; the regex should have caught any bad shape
		// but the underlying cipher.PubKey.Set may add e.g. tweak
		// checks that the regex doesn't.
		return cipher.PubKey{}, "", false
	}
	// Strip any leading "./" the user might have typed defensively.
	path := strings.TrimPrefix(m[2], "./")
	return pk, path, true
}
