// Package clirpc cmd/skywire-cli/commands/rpc/root.go c4-vis-cli
package clirpc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/rpc"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/clicache"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynet"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

const (
	// RPCAddrEnvVar is the environment variable name for the RPC server address
	RPCAddrEnvVar = "SKYWIRE_RPC"
)

var (
	logger = logging.MustGetLogger("skywire-cli")
	// DefaultRPCAddr is the default RPC address (from env var or default value)
	DefaultRPCAddr = getDefaultRPCAddr()
	// Addr is the address (ip:port) of the rpc server
	Addr string
	// Timeout is the timeout for RPC calls in seconds (0 = unlimited)
	Timeout int = 30
	// VisorPK is the public key of the visor to connect to over dmsg
	VisorPK string
	// CliSK is the secret key for authenticating CLI over dmsg
	CliSK string
	// Via, when non-empty, requests proxy to a remote visor through
	// the local visor named by --rpc. Supported schemes:
	//   - "dmsg://<pk>" — local visor opens a dmsg stream to
	//     <pk>:DmsgVisorRPCPort
	//     and bridges bytes back to this CLI (multiplexed onto the
	//     existing --rpc port via cmux + magic-byte prefix).
	//   - "auto://<pk>" — skynet:// when the visor answers over it within
	//     skynet.DefaultSkynetWait, else dmsg://.
	//   - "skynet://<pk>" — local visor proxies via TransportRPCCall
	//     (route ID 0 / VisorRPCPacket).
	//   - "hv://<pk>" (or "hv:<pk>") — local visor, as hypervisor, tunnels
	//     to <pk> over the RPC conn it already holds to that managed
	//     visor, including through sub-hypervisors. No whitelist entry
	//     for the caller is needed on <pk>.
	Via string
)

// dmsgBridgeMagic must match the visor's pkg/visor/dmsg_bridge.go
// const of the same name. Kept as a literal here to avoid a CLI
// import of the visor package's internal constants.
const dmsgBridgeMagic = "SKYBRI"

// Bridge scheme bytes for BridgeConn, matching pkg/visor/rpc_bridge.go.
const (
	// BridgeSchemeDmsg reaches the port over a dmsg stream.
	BridgeSchemeDmsg byte = 0
	// BridgeSchemePortSkynet reaches the port over a skynet route, as `pty exec --transport skynet` does.
	BridgeSchemePortSkynet byte = 3
)

// AddrOfRun is the visor RPC address of the calling command: --rpc, else its
// own SKYWIRE_RPC, else the default. The default of --rpc is read once for the
// process, before a command in skywire sh has its environment.
func AddrOfRun() string { return AddrOr(Addr) }

// AddrOr is flagValue, or the calling command's default when --rpc is not given.
func AddrOr(flagValue string) string {
	if flagValue != DefaultRPCAddr || cmdutil.FlagGiven("rpc") {
		return flagValue
	}
	return getDefaultRPCAddr()
}

// getDefaultRPCAddr returns the RPC address from environment variable or the default value
func getDefaultRPCAddr() string {
	if addr := cmdutil.Getenv(RPCAddrEnvVar); addr != "" {
		return addr
	}
	return skyenv.RPCAddr
}

// Client is used by other skywire-cli commands to query a visor RPC.
// The --rpc flag supports several schemes:
//
//   - "host:port" (default "localhost:3435") — direct TCP to the
//     local visor.
//   - "skynet://<pk>" — route the call to a REMOTE visor over a
//     skywire transport (stcpr/sudph). The CLI dials the local
//     visor as usual; every typed visor.API method gets transparently
//     proxied through the local visor's TransportRPCCall. The local
//     visor's PK must be in the remote visor's hypervisor or
//     dmsgpty whitelist. Transport is auto-created (stcpr→sudph
//     fallback) if one doesn't exist yet.
//   - "dmsg://<pk>" — direct dmsg dial to the remote visor's RPC
//     server. Currently NOT implemented (requires a server-side
//     listener that doesn't exist yet); returns an explicit error.
//
// On dial failure, prints the error to stderr via internal.PrintError
// so one-shot callers see the cause. Long-running reconnect loops
// (group listen, skychat listen) should use ClientQuiet to suppress
// per-retry spam.
func Client(cmdFlags *pflag.FlagSet) (visorapi.API, error) {
	return clientImpl(cmdFlags, false)
}

// ClientQuiet is the silent variant of Client. On dial failure it
// returns the error WITHOUT printing to stderr. Use this from any
// callsite that retries on failure (a noisy loop spamming the same
// "RPC connection failed" line is worse than no message at all —
// the caller knows the dial failed because err is non-nil).
func ClientQuiet(cmdFlags *pflag.FlagSet) (visorapi.API, error) {
	return clientImpl(cmdFlags, true)
}

func clientImpl(cmdFlags *pflag.FlagSet, quiet bool) (visorapi.API, error) {
	// --via takes precedence over --rpc scheme shortcuts. Schemes
	// on --rpc are kept as aliases for backward compat (a brief
	// transition; remove in a later release).
	via := Via
	addr := AddrOfRun()
	switch {
	case via != "":
		// fall through to via dispatch below
	case strings.HasPrefix(addr, "dmsg://"):
		via = addr
		Addr = DefaultRPCAddr
	case strings.HasPrefix(addr, "skynet://"), strings.HasPrefix(addr, "tp://"):
		via = strings.Replace(addr, "tp://", "skynet://", 1)
		Addr = DefaultRPCAddr
	}

	// VisorPK (set by old --visor flag path) routes the same as --via dmsg://
	if VisorPK != "" && via == "" {
		via = "dmsg://" + VisorPK
	}

	if via != "" {
		return viaClient(cmdFlags, via, quiet)
	}

	// Default: TCP connection to local RPC
	const rpcDialTimeout = time.Second * 5
	conn, err := vnet.DialTimeout("tcp", addr, rpcDialTimeout)
	if err != nil {
		if !quiet {
			internal.PrintError(cmdFlags, fmt.Errorf("RPC connection failed; is skywire running?: %v", err))
		}
		return nil, err
	}
	// Timeout of 0 means unlimited
	rpcCallTimeout := time.Duration(Timeout) * time.Second
	// Use logger with RPC address as tag for better identification
	rpcLogger := logging.MustGetLogger(fmt.Sprintf("rpc://%s", addr))
	return visorapi.NewRPCClient(rpcLogger, conn, visorapi.RPCPrefix, rpcCallTimeout), nil
}

// viaClient dispatches a `--via <scheme>://<pk>` request to the
// shared bridge helper with the appropriate scheme byte.
//
// Both dmsg and skynet schemes ride the SAME byte-bridge mechanism
// (the visor's rpc_bridge.go selects which stream type to open
// based on the scheme byte we send). The CLI's rpc.Client speaks
// straight gob to the remote's rpc.Server through the bridge —
// no protocol translation, no JSON-vs-gob wire format issues, all
// 167 typed visor.API methods work transparently.
func viaClient(cmdFlags *pflag.FlagSet, via string, quiet bool) (visorapi.API, error) {
	var rest string
	var scheme byte
	switch {
	case strings.HasPrefix(via, "dmsg://"):
		rest = strings.TrimPrefix(via, "dmsg://")
		scheme = 0 // bridgeSchemeDmsg
	case strings.HasPrefix(via, "skynet://"):
		rest = strings.TrimPrefix(via, "skynet://")
		scheme = 1 // bridgeSchemeSkynet
	case strings.HasPrefix(via, "auto://"):
		rest = strings.TrimPrefix(via, "auto://")
		scheme = viaSchemeAuto
	case strings.HasPrefix(via, "hv:"):
		rest = strings.TrimPrefix(strings.TrimPrefix(via, "hv:"), "//")
		scheme = 2 // bridgeSchemeHypervisor
	default:
		if !quiet {
			internal.PrintError(cmdFlags, fmt.Errorf(
				"--via must be auto://<pk>, dmsg://<pk>[:<port>], skynet://<pk> or hv://<pk>; got %q", via))
		}
		return nil, fmt.Errorf("unsupported --via scheme: %q", via)
	}

	// Split <pk>[:<port>]. Port is optional; defaults to
	// DmsgVisorRPCPort. For skynet the port byte in the bridge
	// header is ignored (VStream has no port concept on route ID 0),
	// but we still parse a trailing port for shape consistency —
	// an operator passing skynet://<pk>:<port> gets the port
	// silently discarded by the visor bridge.
	pkStr := rest
	port := skyenv.DmsgVisorRPCPort
	if idx := strings.Index(rest, ":"); idx >= 0 {
		pkStr = rest[:idx]
		p, err := strconv.ParseUint(rest[idx+1:], 10, 16)
		if err != nil {
			if !quiet {
				internal.PrintError(cmdFlags, fmt.Errorf("invalid port in --via: %w", err))
			}
			return nil, err
		}
		port = uint16(p)
	}
	if scheme == viaSchemeAuto {
		return viaAutoClient(cmdFlags, pkStr, port, quiet)
	}
	return bridgeClient(cmdFlags, scheme, pkStr, port, quiet)
}

// viaSchemeAuto marks auto:// in viaClient. It never goes on the wire.
const viaSchemeAuto byte = 255

// viaAutoClient reaches the visor over skynet:// when it answers a probe call
// within skynet.DefaultSkynetWait, and otherwise over dmsg://.
func viaAutoClient(cmdFlags *pflag.FlagSet, pkStr string, port uint16, quiet bool) (visorapi.API, error) {
	var remotePK cipher.PubKey
	if err := remotePK.UnmarshalText([]byte(pkStr)); err != nil {
		if !quiet {
			internal.PrintError(cmdFlags, fmt.Errorf("invalid PK after scheme: %w", err))
		}
		return nil, err
	}
	if err := viaSkynetProbe(remotePK); err == nil {
		return bridgeClient(cmdFlags, 1, pkStr, port, quiet)
	} else if !quiet {
		logger.WithError(err).Infof("Using dmsg for --via: no skynet answer within %s", skynet.DefaultSkynetWait)
	}
	return bridgeClient(cmdFlags, 0, pkStr, port, quiet)
}

// viaSkynetProbe makes one Uptime call to remotePK over skynet://. An error
// the remote visor sends back still proves the route works.
func viaSkynetProbe(remotePK cipher.PubKey) error {
	conn, err := BridgeConn(1, remotePK, skyenv.DmsgVisorRPCPort)
	if err != nil {
		return err
	}
	probe := visorapi.NewRPCClient(logger, conn, visorapi.RPCPrefix, skynet.DefaultSkynetWait)
	defer conn.Close() //nolint:errcheck
	_, err = probe.Uptime()
	if _, ok := errors.AsType[rpc.ServerError](err); ok {
		return nil
	}
	return err
}

// bridgeClient dials the local visor's CLI RPC port (default
// localhost:3435), sends the bridge magic + header (with the
// scheme byte selecting dmsg or skynet), and returns an
// rpc.Client running over the bridged conn. The visor opens the
// underlying stream using its own identity — no separate CLI
// keypair needed.
// BridgeConn dials the local visor's CLI RPC port, sends the bridge
// magic + header, and returns the RAW bridged conn (no rpc.Client
// wrapper). The visor opens the underlying stream to (remotePK, port)
// using ITS OWN identity — for scheme=0 (dmsg) that is the visor's
// authorized dmsg client, so a peer's dmsgpty whitelist sees the
// visor's PK (e.g. the implicitly-allowed hypervisor) rather than a
// throwaway CLI key, and there is no dmsg-discovery PK collision.
//
// Callers drive whatever protocol they like over the conn and own its
// lifecycle. `cli pty fs mount <pk>` uses this for its via-visor path
// (port = skyenv.DmsgPtyPort, then the sftp-subsystem handshake);
// bridgeClient uses it for the `--via` RPC path (port = visor RPC).
func BridgeConn(scheme byte, remotePK cipher.PubKey, port uint16) (net.Conn, error) {
	localAddr := AddrOfRun()
	if localAddr == "" || strings.Contains(localAddr, "://") {
		localAddr = getDefaultRPCAddr()
	}
	const dialTimeout = time.Second * 5
	conn, err := vnet.DialTimeout("tcp", localAddr, dialTimeout)
	if err != nil {
		return nil, fmt.Errorf("bridge needs the local visor RPC at %s; dial failed: %w", localAddr, err)
	}

	// Header: 6 magic + 1 scheme + 33 PK + 2 LE port = 42 bytes.
	// cmux on the visor side matches the magic prefix and routes
	// the conn to the bridge handler; handler reads the remaining
	// 36 bytes and opens the appropriate stream type.
	header := make([]byte, 6+1+33+2)
	copy(header[:6], dmsgBridgeMagic)
	header[6] = scheme
	copy(header[7:40], remotePK[:])
	binary.LittleEndian.PutUint16(header[40:42], port)
	if _, err := conn.Write(header); err != nil {
		conn.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("bridge: write header: %w", err)
	}
	return conn, nil
}

func bridgeClient(cmdFlags *pflag.FlagSet, scheme byte, pkStr string, port uint16, quiet bool) (visorapi.API, error) {
	var remotePK cipher.PubKey
	if err := remotePK.UnmarshalText([]byte(pkStr)); err != nil {
		if !quiet {
			internal.PrintError(cmdFlags, fmt.Errorf("invalid PK after scheme: %w", err))
		}
		return nil, err
	}

	conn, err := BridgeConn(scheme, remotePK, port)
	if err != nil {
		if !quiet {
			internal.PrintError(cmdFlags, err)
		}
		return nil, err
	}

	rpcCallTimeout := time.Duration(Timeout) * time.Second
	schemeName := [...]string{"dmsg", "skynet", "hv"}[min(int(scheme), 2)]
	rpcLogger := logging.MustGetLogger(fmt.Sprintf("%s://%s", schemeName, pkStr))
	return visorapi.NewRPCClient(rpcLogger, conn, visorapi.RPCPrefix, rpcCallTimeout), nil
}

// DmsgClient creates an RPC client over dmsg
func DmsgClient(cmdFlags *pflag.FlagSet) (visorapi.API, error) {
	// Parse visor public key
	visorPubKey := cipher.PubKey{}
	if err := visorPubKey.UnmarshalText([]byte(VisorPK)); err != nil {
		internal.PrintError(cmdFlags, fmt.Errorf("invalid visor public key: %v", err))
		return nil, err
	}

	// Parse CLI secret key. The standalone dmsg client needs a
	// keypair distinct from the local visor's — dmsg-discovery
	// rejects duplicate PK registrations, so reusing the visor's
	// SK from /opt/skywire/skywire.json on the same host hits a
	// PK-already-registered EOF before any stream can open.
	//
	// In practice this means operators have to add a dedicated
	// CLI keypair to the remote visor's dmsgpty whitelist and
	// pass --cli <sk> here. The future bridge architecture (CLI
	// borrows the local visor's dmsg client via an RPC proxy
	// method) will lift this requirement; until then the explicit
	// --cli flag is the auth path.
	var cliPK cipher.PubKey
	var cliSK cipher.SecKey
	if CliSK != "" {
		if err := cliSK.UnmarshalText([]byte(CliSK)); err != nil {
			internal.PrintError(cmdFlags, fmt.Errorf("invalid CLI secret key: %v", err))
			return nil, err
		}
		var err error
		cliPK, err = cliSK.PubKey()
		if err != nil {
			internal.PrintError(cmdFlags, fmt.Errorf("failed to derive public key: %v", err))
			return nil, err
		}
		logger.Infof("Using --cli key: %s", cliPK)
	} else {
		cliPK, cliSK = cipher.GenerateKeyPair()
		logger.Warnf("No --cli key provided, using ephemeral key (rejected by any whitelisted listener): %s", cliPK)
	}

	// Create dmsg client
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*30)
	defer cancel()

	dmsgConf := &dmsg.Config{
		MinSessions:    1,
		UpdateInterval: time.Minute,
	}

	// Use production dmsg discovery
	dmsgDisc := disc.NewHTTP(deployment.Prod.DmsgDiscovery, &http.Client{}, logger)

	dmsgC := dmsg.NewClient(cliPK, cliSK, dmsgDisc, dmsgConf)
	go dmsgC.Serve(context.Background())

	// Wait for dmsg client to be ready
	select {
	case <-dmsgC.Ready():
		logger.Info("Dmsg client ready")
	case <-ctx.Done():
		internal.PrintError(cmdFlags, fmt.Errorf("dmsg client initialization timed out"))
		return nil, ctx.Err()
	}

	// Dial visor over dmsg at the visor-RPC port. Previously this
	// dialed DmsgHypervisorPort 46 which is wrong-direction (visors
	// DIAL hypervisors there; the hypervisor side runs rpc.Client,
	// not rpc.Server). DmsgVisorRPCPort is the correct port —
	// visor runs rpc.Server.ServeConn on accepted streams there,
	// gated by the same hypervisor + dmsgpty whitelist as
	// TransportRPCServer.
	addr := dmsg.Addr{PK: visorPubKey, Port: skyenv.DmsgVisorRPCPort}
	logger.Infof("Dialing visor %s over dmsg on port %d...", visorPubKey, skyenv.DmsgVisorRPCPort)

	conn, err := dmsgC.Dial(ctx, addr)
	if err != nil {
		internal.PrintError(cmdFlags, fmt.Errorf("failed to dial visor over dmsg: %v", err))
		return nil, err
	}

	logger.Info("Connected to visor over dmsg")
	// Use the configured timeout for RPC calls
	rpcCallTimeout := time.Duration(Timeout) * time.Second
	// Use logger with dmsg address as tag for better identification
	dmsgLogger := logging.MustGetLogger(fmt.Sprintf("dmsg://%s", VisorPK))
	return visorapi.NewRPCClient(dmsgLogger, conn, visorapi.RPCPrefix, rpcCallTimeout), nil
}

var (
	// NoCXO disables the CXO subscriber step in FetchServiceURL.
	NoCXO bool
	// NoRPC disables the RPC step in FetchServiceURL.
	NoRPC bool
	// NoDmsg disables the direct DMSG HTTP step in FetchServiceURL.
	NoDmsg bool
	// FetchSK, when set, is the secret key to use for the direct DMSG HTTP
	// step's ephemeral client. Otherwise the precedence in resolveFetchIdentity
	// applies (--config -> $DMSG_SK -> $DMSGCURL_SK -> ephemeral random).
	FetchSK cipher.SecKey
	// FetchConfigPath is a path to a JSON config supplying the SK and an
	// optional dmsg-bootstrap section. Lets operators keep the SK out of
	// shell history. See FetchConfig for the file shape.
	FetchConfigPath string
)

// FetchConfig is the minimal CLI-side identity/dmsg-bootstrap config consumed
// by --config. The schema is compatible with a visor's skywire.json: top-level
// "sk"/"pk" + a "dmsg" block with "discovery_dmsg" and "servers", so the same
// file can be reused for both purposes. Extra fields in the file are ignored.
type FetchConfig struct {
	SK   cipher.SecKey    `json:"sk,omitempty"`
	PK   cipher.PubKey    `json:"pk,omitempty"`
	Dmsg dmsgc.DmsgConfig `json:"dmsg,omitempty"`
}

// RegisterFetchFlags adds the fetch-path flags to a command. Call this in
// init() for any command that uses FetchServiceURL. There is no plain-HTTP
// step — deployment services are reached over CXO/DMSG only; for ad-hoc
// browser access, point the browser at the visor's dmsgweb resolving proxy
// instead of relying on a clearnet hop.
//
// Flags:
//
//	--no-cxo     skip the CXO subscriber-cache step.
//	--no-rpc     skip the visor RPC (DmsgHTTP) step; forces fall-through to the
//	             direct DMSG step using a CLI-owned dmsg client.
//	--no-dmsg    skip the direct DMSG HTTP step.
//	--sk         secret key (hex) for the CLI-owned dmsg client when the direct
//	             step runs (--no-rpc or RPC unavailable). Visible in shell
//	             history — prefer --config for production use.
//	--config     path to a JSON file supplying {"sk":..., "dmsg":{...}}. SK
//	             precedence: --sk > --config > $DMSG_SK > $DMSGCURL_SK > random
//	             ephemeral. Dmsg.Servers from the config seeds the direct
//	             client; absent, the embedded deployment server set is used.
func RegisterFetchFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&NoCXO, "no-cxo", false, "skip CXO subscriber-cache step")
	cmd.Flags().BoolVar(&NoRPC, "no-rpc", false, "skip visor RPC (DmsgHTTP) step")
	cmd.Flags().BoolVar(&NoDmsg, "no-dmsg", false, "skip direct DMSG HTTP step")
	cmd.Flags().Var(&FetchSK, "sk",
		"secret key for the CLI-owned dmsg client (random if unset; prefer --config to avoid shell-history leak)")
	cmd.Flags().StringVar(&FetchConfigPath, "config", "",
		"path to a JSON file with the CLI's dmsg identity + bootstrap (see clirpc.FetchConfig)")
}

// resolveFetchIdentity picks the secret key and bootstrap server set the
// direct-DMSG step will use, in this precedence:
//
//  1. --sk flag (flags.Changed("sk"))
//  2. --config path: parsed as FetchConfig; SK and Dmsg.Servers taken from it
//  3. $DMSG_SK environment variable (same convention as `dmsg curl`/`dmsg cat`)
//  4. $DMSGCURL_SK environment variable (same convention as log-fetch helpers)
//  5. ephemeral random key (cipher.GenerateKeyPair)
//
// servers comes from --config when set, else from dmsg.Prod.DmsgServers.
// Returns (pk, sk, servers, label) — label describes the resolution path
// for logging.
func resolveFetchIdentity(flags *pflag.FlagSet) (cipher.PubKey, cipher.SecKey, []disc.Entry, string) {
	servers := dmsg.Prod.DmsgServers
	label := "ephemeral"

	if flags != nil && flags.Changed("sk") {
		pk, err := FetchSK.PubKey()
		if err == nil {
			return pk, FetchSK, servers, "--sk flag"
		}
		logger.Debugf("--sk flag set but pubkey derivation failed: %v; falling through", err)
	}

	if FetchConfigPath != "" {
		raw, err := os.ReadFile(FetchConfigPath) //nolint:gosec
		if err != nil {
			logger.Debugf("--config %q read failed: %v; falling through", FetchConfigPath, err)
		} else {
			var fc FetchConfig
			if jerr := json.Unmarshal(raw, &fc); jerr != nil {
				logger.Debugf("--config %q parse failed: %v; falling through", FetchConfigPath, jerr)
			} else {
				if len(fc.Dmsg.Servers) > 0 {
					srv := make([]disc.Entry, 0, len(fc.Dmsg.Servers))
					for _, e := range fc.Dmsg.Servers {
						if e == nil {
							continue
						}
						srv = append(srv, *e)
					}
					if len(srv) > 0 {
						servers = srv
					}
				}
				if !fc.SK.Null() {
					pk, perr := fc.SK.PubKey()
					if perr == nil {
						return pk, fc.SK, servers, "--config sk"
					}
					logger.Debugf("--config sk pubkey derivation failed: %v", perr)
				}
			}
		}
	}

	for _, env := range []string{"DMSG_SK", "DMSGCURL_SK"} {
		if v := cmdutil.Getenv(env); v != "" {
			var sk cipher.SecKey
			if err := sk.Set(v); err == nil {
				pk, perr := sk.PubKey()
				if perr == nil {
					return pk, sk, servers, "$" + env
				}
				logger.Debugf("$%s pubkey derivation failed: %v", env, perr)
			} else {
				logger.Debugf("$%s parse failed: %v", env, err)
			}
		}
	}

	pk, sk := cipher.GenerateKeyPair()
	return pk, sk, servers, label
}

// isDmsgURL reports whether the given URL is a dmsg:// scheme URL that
// the visor's DmsgHTTP RPC can handle directly.
func isDmsgURL(u string) bool {
	return len(u) >= 7 && u[:7] == "dmsg://"
}

// DmsgURLForHTTP looks up the DMSG equivalent URL for an HTTP service URL.
// Returns empty string if no DMSG address is known for the service.
//
// Exported so callers outside cmd/skywire-cli/commands/rpc (notably
// cli log) can rewrite a service URL to its dmsg-form before fetching
// over a caller-owned dmsg.Client, avoiding a plain-HTTP hop through
// the deployment-services HTTP edge.
func DmsgURLForHTTP(httpURL string) string {
	// Map HTTP base URLs to their DMSG counterparts from the deployment config
	mappings := map[string]string{
		deployment.Prod.TransportDiscovery: deployment.Prod.TransportDiscoveryDmsg,
		deployment.Prod.DmsgDiscovery:      deployment.Prod.DmsgDiscoveryDmsg,
		deployment.Prod.AddressResolver:    deployment.Prod.AddressResolverDmsg,
		deployment.Prod.RouteFinder:        deployment.Prod.RouteFinderDmsg,
		deployment.Prod.ServiceDiscovery:   deployment.Prod.ServiceDiscoveryDmsg,
	}
	for httpBase, dmsgBase := range mappings {
		if httpBase != "" && dmsgBase != "" && len(httpURL) >= len(httpBase) && httpURL[:len(httpBase)] == httpBase {
			// Replace the HTTP base with the DMSG base, keep the path
			return dmsgBase + httpURL[len(httpBase):]
		}
	}
	return ""
}

// cxoFeedForURL maps a deployment-service HTTP/DMSG URL to the CXO
// (feed, path) pair the visor's lazy-on-demand subscriber publishes
// for it. Returns ok=false when no CXO mirror is configured for the
// URL — the caller falls through to the existing RPC/DMSG/HTTP chain.
//
// Adding a new feed: register a publisher on the service side, a
// matching subscriber on the visor side, and add a row here. The
// CLI fetch chain picks it up automatically.
//
// Standalone uptime tracker (deployment.Prod.UptimeTracker /
// UptimeTrackerDmsg) is intentionally absent — the service is being
// deprecated; mirroring it over CXO would just be sunk effort.
func cxoFeedForURL(rawURL string) (feed, path string, ok bool) {
	// TPD /metrics → "tpd-metrics" feed, "metrics/days/<n>" path.
	// The path stays the request form the visor's FetchCXO parses; the
	// feed itself is one leaf per calendar day, so ANY window up to the
	// published history is now CXO-eligible rather than only the three
	// the old publisher happened to write.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/metrics") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/metrics") {
		days := queryParamInt(rawURL, "days", -1)
		if days >= 1 && days <= 30 {
			return "tpd-metrics", fmt.Sprintf("metrics/days/%d", days), true
		}
		return "", "", false
	}

	// TPD /uptimes → "tpd-uptime" feed. The publisher writes per-day
	// windows; the CLI's graph commands hit /uptimes?v=v3 without an
	// explicit days param so we read the 30d bucket which always
	// contains today's data and trims older days client-side.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/uptimes") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/uptimes") {
		// Only v3 carries timeline bitmaps — v1/v2 callers don't
		// gain anything from CXO over the existing chain since the
		// payload is small.
		if v := queryParam(rawURL, "v"); v == "v3" {
			// Honor an explicit &days=N (the publisher writes {1,7,30});
			// default to 30 when omitted, for back-compat with the graph
			// commands. Online-filter callers (pv/sd/proxy) pass days=1 —
			// they read only .on, so the 30-day daily bitmap per visor is
			// ~30x the payload they never look at.
			days := queryParamInt(rawURL, "days", 30)
			if days != 1 && days != 7 && days != 30 {
				days = 30
			}
			return "tpd-uptime", fmt.Sprintf("uptimes/days/%d", days), true
		}
		return "", "", false
	}

	// SD /api/services?type=X → "sd-services" feed. The visor's
	// CXOSubscriptionManager already maintains a materialized
	// FeedSDServices snapshot for TabCLIServices and TabAutoconnect;
	// the FetchCXO branch just walks it for the requested type.
	if isUnderBase(rawURL, deployment.Prod.ServiceDiscovery, "/api/services") ||
		isUnderBase(rawURL, deployment.Prod.ServiceDiscoveryDmsg, "/api/services") {
		if t := queryParam(rawURL, "type"); t != "" {
			return "sd-services", "type/" + t, true
		}
		return "", "", false
	}

	// TPD /all-transports/per-key-stats → "tpd-perkey" feed, "keys" path:
	// the same body, from the per-key feed. Like /all-transports/stats the
	// publisher writes only the default (self-transports included) table,
	// so an explicit ?selfTransports= falls through to HTTP.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/all-transports/per-key-stats") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/all-transports/per-key-stats") {
		if queryParam(rawURL, "selfTransports") != "" {
			return "", "", false
		}
		return "tpd-perkey", "keys", true
	}

	// TPD /all-transports/stats → "tpd-stats" feed, "network" path.
	// isUnderBase matches base+suffix exactly, so this is a distinct
	// endpoint from /all-transports below and the order of the two
	// blocks does not matter. The publisher writes only the default
	// (self-transports included) variant, so an explicit
	// ?selfTransports= falls through to the HTTP chain rather than
	// being answered with a body that counted a different set.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/all-transports/stats") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/all-transports/stats") {
		if queryParam(rawURL, "selfTransports") != "" {
			return "", "", false
		}
		return "tpd-stats", "network", true
	}

	// TPD /metric (SINGULAR — the daily aggregate) → "tpd-stats" feed,
	// "daily" path. Distinct from /metrics above: isUnderBase matches
	// base+suffix exactly, so "/metrics?days=30" does not match the
	// "/metric" target.
	//
	// The publisher writes ONE window (statsDailyDays, currently 30). A
	// caller asking for a shorter window would be handed more days than
	// it asked for, so anything but the published window falls through
	// to HTTP rather than being answered with a wider series.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/metric") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/metric") {
		if days := queryParamInt(rawURL, "days", 30); days == 30 {
			return "tpd-stats", "daily", true
		}
		return "", "", false
	}

	// TPD /version → "tpd-stats" feed, "versions" path. Same rule for
	// the ?on= online filter: the publisher writes the unfiltered
	// histogram, which is what the endpoint serves by default.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/version") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/version") {
		if on := queryParam(rawURL, "on"); on != "" && on != "all" && on != "none" {
			return "", "", false
		}
		return "tpd-stats", "versions", true
	}

	// TPD /all-transports → "tpd-all-transports" feed. The publisher
	// emits two variants (with-self / without-self) on a 60s
	// cadence; the CLI's `pv -t`, `tp tree`, and `tp viz` callers
	// hit /all-transports without an explicit selfTransports flag,
	// which the TPD endpoint serves as "without self".
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/all-transports") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/all-transports") {
		return "tpd-all-transports", "without-self", true
	}

	return "", "", false
}

// isUnderBase reports whether rawURL matches `base + suffix` exactly
// or with a query string. A trailing sub-path (e.g. /per-key-stats on
// top of /all-transports) is a different endpoint and must not match.
// Empty bases never match.
func isUnderBase(rawURL, base, suffix string) bool {
	if base == "" {
		return false
	}
	target := base + suffix
	if len(rawURL) < len(target) || rawURL[:len(target)] != target {
		return false
	}
	if len(rawURL) == len(target) {
		return true
	}
	next := rawURL[len(target)]
	return next == '?' || next == '#'
}

// queryParam extracts a single query-string value by name. Returns
// "" when the URL has no query, when the key is absent, or when
// parsing fails. (Stdlib's url.Parse handles these edges; we just
// pick out the value.)
func queryParam(rawURL, name string) string {
	idx := -1
	for i := 0; i < len(rawURL); i++ {
		if rawURL[i] == '?' {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ""
	}
	q := rawURL[idx+1:]
	for _, kv := range splitOn(q, '&') {
		eq := -1
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				eq = i
				break
			}
		}
		if eq < 0 {
			continue
		}
		if kv[:eq] == name {
			return kv[eq+1:]
		}
	}
	return ""
}

// queryParamInt is queryParam parsed as an int with a fallback when
// missing or unparseable.
func queryParamInt(rawURL, name string, fallback int) int {
	v := queryParam(rawURL, name)
	if v == "" {
		return fallback
	}
	n := 0
	for _, c := range v {
		if c < '0' || c > '9' {
			return fallback
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func splitOn(s string, sep byte) []string {
	out := []string{}
	last := 0
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			out = append(out, s[last:i])
			last = i + 1
		}
	}
	out = append(out, s[last:])
	return out
}

// fetchViaDmsgDirect creates ephemeral DMSG direct clients — one per DMSG server —
// and uses a FallbackRoundTripper to try each until one reaches the target service.
// This matches the pattern used by `skywire dmsg curl -B`: services connect to DMSG
// servers directly (not via discovery), so we must connect to each server to find them.
func fetchViaDmsgDirect(flags *pflag.FlagSet, dmsgURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Keep the direct-client loggers quiet. They otherwise dump
	// session-open / yamux / EOF / entry-delete chatter at debug level
	// for every fetch, which drowns the caller's own output. Use a
	// dedicated master logger so we don't mutate the global one.
	dmaster := logging.NewMasterLogger()
	dmaster.SetLevel(logging.ErrorLevel)
	dlog := dmaster.PackageLogger("cli:dmsg-fetch")

	pk, sk, servers, idSource := resolveFetchIdentity(flags)
	logger.Debugf("direct DMSG identity: pk=%s source=%s", pk, idSource)
	if len(servers) == 0 {
		return nil, fmt.Errorf("no DMSG servers configured")
	}

	// Connect to each DMSG server via a separate direct client (same as dmsg curl -B)
	var dmsgClients []*dmsg.Client
	destination := dmsg.ExtractPKFromDmsgAddr(dmsgURL)
	for _, server := range servers {
		dmsgDC, closeFn, err := dmsgclient.StartDmsgDirectWithServers(ctx, dlog, pk, sk, "", []*disc.Entry{&server}, 1, destination)
		if err != nil {
			dlog.WithError(err).Debug("Failed to start direct client for server, skipping...")
			continue
		}
		dmsgClients = append(dmsgClients, dmsgDC)
		defer closeFn()
	}

	if len(dmsgClients) == 0 {
		return nil, fmt.Errorf("failed to connect to any DMSG servers")
	}

	// FallbackRoundTripper tries each client until one succeeds
	client := &http.Client{
		Transport: dmsgclient.NewFallbackRoundTripper(ctx, dmsgClients),
		Timeout:   30 * time.Second,
	}

	resp, err := client.Get(dmsgURL) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("DMSG HTTP request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read DMSG response: %w", err)
	}

	if resp.StatusCode >= 300 {
		return body, fmt.Errorf("DMSG HTTP %d: %s", resp.StatusCode, string(body))
	}

	return body, nil
}

// FetchCachedServiceURL is a drop-in replacement for cliutil.GetData that
// routes the fetch through FetchServiceURL (RPC → DMSG → HTTP) instead of
// going straight to HTTP.
//
// Caching semantics:
//   - If cachefile == "", caching is disabled and we fetch fresh every call.
//     Otherwise the cachefile argument is treated as a non-empty marker for
//     "caching enabled"; the actual storage is a single bbolt DB at
//     pkg/clicache's DefaultPath (NOT the per-URL JSON file the legacy
//     code used). The bbolt approach replaces the older /tmp/<host>/<endpoint>.json
//     files which couldn't be shared across users due to umask downgrade.
//   - If a cached entry exists and is younger than cacheFilesAge minutes,
//     its body is returned as-is.
//   - Otherwise we fetch via FetchServiceURL and write the response through
//     to the bbolt cache for the next call.
//   - On fetch failure, a stale cached entry is returned as a last resort
//     rather than propagating an empty string — UNLESS the caller passed
//     cacheFilesAge == 0, which signals "I want fresh data, no fallback".
//     A loud failure is better than a silent stale response for callers
//     that explicitly opted out of caching (e.g. nightly reward calcs
//     that script against today's date and have no way to detect that
//     the body they got was yesterday's).
//   - When a stale entry IS returned, a warning is logged so callers
//     who didn't opt out can still notice the data isn't fresh.
//
// Returns the response body as a string, or "" if every path failed and
// there was no cache to fall back on. Errors are logged at debug level.
func FetchCachedServiceURL(cmdFlags *pflag.FlagSet, cachefile, thisurl string, cacheFilesAge int) string {
	// When the URL is mirrored over CXO, the visor's bbolt-backed CXO
	// subscriber IS the cache: FetchServiceURL's step 0 reads it as a
	// local snapshot with no round-trip and no rate-limit cost. Layering
	// the legacy disk-cache staleness window on top of that only shadows
	// fresh CXO data with an up-to-cacheFilesAge-minutes-old copy — the
	// exact cause of `ut -os` reporting a stale online count while
	// `ut tpd -os` (a differently-keyed cache entry that had expired)
	// showed the live number. So for CXO-backed URLs, skip the clicache
	// freshness shadow, the write-through, and the stale fallback, and
	// read straight through. Custom `--url` targets don't match a prod
	// feed, so they keep the disk-cache path (offline fallback intact).
	if _, _, cxoBacked := cxoFeedForURL(thisurl); cxoBacked {
		body, err := FetchServiceURL(cmdFlags, thisurl)
		if err != nil {
			logger.Debugf("FetchCachedServiceURL: CXO-backed fetch failed for %s: %v", thisurl, err)
			return ""
		}
		return string(body)
	}

	cache := getCLICacheIfEnabled(cachefile)
	maxAge := time.Duration(cacheFilesAge) * time.Minute

	// Serve a fresh cache entry if we have one.
	if cache != nil {
		if e, ok := cache.Fresh(thisurl, maxAge); ok {
			return string(e.Body)
		}
	}

	// Fetch via the RPC → DMSG → HTTP chain.
	body, err := FetchServiceURL(cmdFlags, thisurl)
	if err != nil {
		logger.Debugf("FetchCachedServiceURL: all fetch paths failed for %s: %v", thisurl, err)
		// Last-ditch: return stale cache if we have one, but only when
		// the caller hasn't explicitly opted out of caching. cacheFilesAge
		// == 0 means "fresh only, don't lie to me with yesterday's data";
		// honoring that here keeps --cache-age 0 semantically meaningful
		// even when the fresh-fetch chain has failed.
		if cache != nil && cacheFilesAge > 0 {
			if e, ok := cache.Get(thisurl); ok {
				logger.Warnf("FetchCachedServiceURL: fresh fetch failed for %s; serving stale cache (data may be out of date)", thisurl)
				return string(e.Body)
			}
		}
		return ""
	}

	// Write-through to cache for next call. Non-fatal on error.
	if cache != nil {
		if werr := cache.Put(thisurl, body); werr != nil {
			logger.Debugf("FetchCachedServiceURL: cache put failed for %s: %v", thisurl, werr)
		}
	}
	return string(body)
}

// IntegratedUptimeURL builds the URL for the TPD-integrated uptime
// tracker's visor-uptime endpoint: the transport-discovery base with
// ?v=v3. v3 is the version cxoFeedForURL mirrors over CXO (feed
// "tpd-uptime", path uptimes/days/30), so a fetch through
// FetchCachedServiceURL / FetchIntegratedUptimes flows over the
// CXO→DMSG→HTTP chain and NEVER dials the deprecated standalone uptime
// tracker. An empty tpdBase falls back to
// deployment.Prod.TransportDiscovery.
//
// v3 is a strict superset of v2: every entry still carries {pk, on,
// version, daily}, with the per-day timeline bitmap added. Consumers
// that only read the online flag or the daily percentages therefore
// work against the v3 payload unchanged.
func IntegratedUptimeURL(tpdBase string) string {
	return IntegratedUptimeURLDays(tpdBase, 30)
}

// IntegratedUptimeURLDays is IntegratedUptimeURL with an explicit uptime
// window: days ∈ {1,7,30}, the buckets the TPD publishes (uptimes/days/<n>).
// Callers that only read the online flag (pv / sd / proxy filtering) pass
// days=1 — the .on flag is present in every window, so pulling the 30-day
// daily bitmap for every visor is pure over-fetch. Daily-percentage callers
// (the `ut` command) pass a wider window. An unknown value falls back to 30
// in cxoFeedForURL.
func IntegratedUptimeURLDays(tpdBase string, days int) string {
	if tpdBase == "" {
		tpdBase = deployment.Prod.TransportDiscovery
	}
	return fmt.Sprintf("%s/uptimes?v=v3&days=%d", strings.TrimRight(tpdBase, "/"), days)
}

// FetchIntegratedUptimes fetches the []VisorSummary v3 payload from the
// TPD-integrated uptime tracker via the shared cached fetch chain
// (CXO→DMSG→HTTP + disk cache). tpdBase is the transport-discovery base
// URL (empty = prod). The returned JSON has the same {pk, on, ...}
// shape v2 had, so existing jq filters keep working. Returns "" only
// when every fetch path failed AND there was no cache to fall back on;
// callers must treat "" as "no online data" and must not build JSON
// from it (an empty string is not valid JSON).
func FetchIntegratedUptimes(cmdFlags *pflag.FlagSet, tpdBase, cachefile string, cacheFilesAge int) string {
	return FetchCachedServiceURL(cmdFlags, cachefile, IntegratedUptimeURL(tpdBase), cacheFilesAge)
}

// FetchIntegratedUptimesDays is FetchIntegratedUptimes with an explicit
// uptime window (days ∈ {1,7,30}). Online-status-only callers (visor
// list / online filters) pass days=1: the .on flag is present in every
// window, so pulling the 30-day daily bitmap for thousands of visors is
// pure over-fetch that bloats the payload past the RPC DmsgHTTP timeout.
// Matches the days=1 usage in pv / sd / proxy / vpn.
func FetchIntegratedUptimesDays(cmdFlags *pflag.FlagSet, tpdBase, cachefile string, cacheFilesAge, days int) string {
	return FetchCachedServiceURL(cmdFlags, cachefile, IntegratedUptimeURLDays(tpdBase, days), cacheFilesAge)
}

var (
	cliCacheOnce sync.Once
	cliCache     *clicache.Cache
)

// getCLICacheIfEnabled returns the process-singleton bbolt cache iff
// cachefile is non-empty (the historical "caching on" signal). The
// argument's path is no longer used — the DB location is resolved
// via clicache.DefaultPath. Returns nil when caching is disabled or
// when the DB couldn't be opened (e.g. another CLI holds the lock);
// callers treat nil as "no cache, fetch fresh every call".
func getCLICacheIfEnabled(cachefile string) *clicache.Cache {
	if cachefile == "" {
		return nil
	}
	cliCacheOnce.Do(func() {
		path, err := clicache.DefaultPath()
		if err != nil {
			logger.Debugf("clicache: resolve default path: %v", err)
			return
		}
		c, err := clicache.Open(path)
		if err != nil {
			logger.Debugf("clicache: open %s: %v", path, err)
			return
		}
		cliCache = c
	})
	return cliCache
}

// FetchServiceURL fetches a URL from a deployment service over a CXO/DMSG-only
// chain — there is NO plain-HTTP fallback:
//  0. CXO — read the visor's local subscriber-cache snapshot (no round-trip)
//  1. RPC — ask the running visor to proxy the request over DMSG (DmsgHTTP RPC)
//  2. DMSG direct — ephemeral DMSG client (only when --no-rpc)
//
// The plain-HTTP hop was removed deliberately: deployment services are all
// dmsg-mapped (see DmsgURLForHTTP), the clearnet fallback was firing
// erroneously, and there's no value in maintaining it — for ad-hoc browser
// access to deployment data, point the browser at the visor's dmsgweb resolving
// proxy. Steps can be disabled via --no-cxo, --no-rpc, and --no-dmsg.
func FetchServiceURL(cmdFlags *pflag.FlagSet, url string) ([]byte, error) {
	var lastErr error

	// Step 0: CXO subscriber cache. When the URL maps to a feed the
	// visor already subscribes to, the cached payload is a local
	// memory read — no DMSG round-trip, no service round-trip. Falls
	// through silently on miss; the visor's lazy-on-demand
	// connect-with-cooldown keeps repeated probes from costing more
	// than the first one when the publisher is down.
	if !NoCXO {
		if feed, path, ok := cxoFeedForURL(url); ok {
			if rpcClient, err := Client(cmdFlags); err == nil {
				resp, err := rpcClient.FetchCXO(visorapi.FetchCXOArgs{Feed: feed, Path: path})
				if err == nil && resp != nil && resp.Hit && len(resp.Body) > 0 {
					// Trace, not Debug: the deployment-service fetch chain
					// (CXO → RPC → DMSG) is normal plumbing, and the CLI's
					// package logger runs at Debug by default — so a Debug
					// here prints this on ordinary read commands (`tp tree`,
					// `ut`, `pv`) and pollutes their stdout. Trace keeps it
					// available under an explicit trace level.
					logger.Tracef("CXO hit for %s (feed=%s path=%s, root@%s)",
						url, feed, path, resp.LastRootAt.Format(time.RFC3339))
					return resp.Body, nil
				}
				if err != nil {
					logger.Tracef("CXO probe error for %s: %v", url, err)
				} else if resp != nil {
					logger.Tracef("CXO miss for %s: %s", url, resp.Reason)
				}
			} else {
				logger.Tracef("CXO step skipped (no RPC client): %v", err)
			}
		}
	}

	// The visor's DmsgHTTP RPC parses req.Host as a dmsg.Addr (PK:port),
	// so hostname-based http:// URLs like http://dmsgd.skywire.skycoin.com
	// cannot be handled — they always fail with "invalid host address".
	// Resolve the http URL to its dmsg:// equivalent via the deployment
	// map before calling RPC; if no mapping exists we skip step 1 and
	// rely on step 2/3.
	rpcURL := url
	if dmsgEquiv := DmsgURLForHTTP(url); dmsgEquiv != "" {
		rpcURL = dmsgEquiv
	}

	// Step 1: Try visor RPC (proxies over DMSG via DmsgHTTP)
	if !NoRPC && (rpcURL != url || isDmsgURL(url)) {
		rpcClient, err := Client(cmdFlags)
		if err == nil {
			resp, err := rpcClient.DmsgHTTP(visorapi.DmsgHTTPRequest{
				URL:    rpcURL,
				Method: "GET",
			})
			if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return resp.Body, nil
			}
			if err != nil {
				lastErr = fmt.Errorf("RPC DmsgHTTP: %w", err)
				logger.Debugf("RPC DmsgHTTP failed for %s: %v", rpcURL, err)
			} else {
				lastErr = fmt.Errorf("RPC DmsgHTTP: status %d", resp.StatusCode)
				logger.Debugf("RPC DmsgHTTP status %d for %s", resp.StatusCode, rpcURL)
			}
		} else {
			lastErr = fmt.Errorf("RPC: %w", err)
			logger.Debugf("RPC not available: %v", err)
		}
	} else if !NoRPC {
		logger.Debugf("Skipping RPC step: no DMSG mapping for %s", url)
	}

	// Step 2: Direct DMSG HTTP (ephemeral client).
	// Only used when visor RPC is explicitly disabled (--no-rpc).
	// Step 1 (visor RPC) already handles DMSG access through the visor's
	// existing sessions. Step 2 creates an ephemeral DMSG client which
	// does discovery lookups that hang for services with server entries.
	if !NoDmsg && NoRPC {
		dmsgURL := DmsgURLForHTTP(url)
		if dmsgURL != "" {
			logger.Debugf("Trying direct DMSG fetch: %s", dmsgURL)
			body, err := fetchViaDmsgDirect(cmdFlags, dmsgURL)
			if err == nil {
				return body, nil
			}
			lastErr = fmt.Errorf("DMSG direct: %w", err)
			logger.Debugf("DMSG direct failed for %s: %v", dmsgURL, err)
		} else {
			logger.Debugf("No DMSG address known for %s, skipping DMSG step", url)
		}
	}

	// No plain-HTTP fallback: deployment services are reached over CXO/DMSG
	// only. A dmsg-mapped service that fails CXO + DMSG errors below rather than
	// dropping to clearnet.

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("all fetch methods disabled or unavailable for %s", url)
}
