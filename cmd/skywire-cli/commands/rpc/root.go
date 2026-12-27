// Package clirpc cmd/skywire-cli/commands/rpc/root.go c4-vis-cli
package clirpc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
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
	// RequestTimeout is the --timeout of the commands that fetch from a
	// service. 0 leaves the RPC timeout and the limits of each fetch step.
	RequestTimeout time.Duration
	// VisorPK is the public key of the visor to connect to over dmsg
	VisorPK string
	// Via, when set, proxies to a remote visor through the local one. Schemes are dmsg://,
	// auto:// (skynet else dmsg), skynet:// and hv:// (as hypervisor, no whitelist needed).
	Via string
)

// dmsgBridgeMagic must match the const of the same name in pkg/visor/dmsg_bridge.go.
const dmsgBridgeMagic = "SKYBRI"

// Bridge scheme bytes for BridgeConn, matching pkg/visor/rpc_bridge.go.
const (
	// BridgeSchemeDmsg reaches the port over a dmsg stream.
	BridgeSchemeDmsg byte = 0
	// BridgeSchemePortSkynet reaches the port over a skynet route, as `pty exec --transport skynet` does.
	BridgeSchemePortSkynet byte = 3
)

// AddrOfRun is the calling command's visor RPC address (--rpc, else its SKYWIRE_RPC, else
// default), since --rpc's default is read once, before skywire sh sets the environment.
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

// Client dials the visor RPC given by --rpc (host:port, skynet://<pk>, or the
// unimplemented dmsg://) and prints dial errors. Retry loops should use ClientQuiet.
func Client(cmdFlags *pflag.FlagSet) (visorapi.API, error) {
	return clientImpl(cmdFlags, false)
}

// ClientQuiet is Client without printing dial errors to stderr, for callers that retry.
func ClientQuiet(cmdFlags *pflag.FlagSet) (visorapi.API, error) {
	return clientImpl(cmdFlags, true)
}

func clientImpl(cmdFlags *pflag.FlagSet, quiet bool) (visorapi.API, error) {
	// --via takes precedence over the scheme shortcuts on --rpc, which are kept for backward
	// compat until a later release.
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
	// Use logger with RPC address as tag for better identification
	rpcLogger := logging.MustGetLogger(fmt.Sprintf("rpc://%s", addr))
	return visorapi.NewRPCClient(rpcLogger, conn, visorapi.RPCPrefix, callTimeout()), nil
}

// callTimeout limits one RPC call, 0 for no limit.
func callTimeout() time.Duration {
	if RequestTimeout > 0 {
		return RequestTimeout
	}
	return time.Duration(Timeout) * time.Second
}

// viaClient handles `--via` over the visor's byte bridge, where rpc.Client speaks plain
// gob to the remote server. Both dmsg and skynet use it, chosen by the scheme byte.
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

	// Split <pk>[:<port>], default DmsgVisorRPCPort. For skynet the visor ignores the port,
	// but it is still parsed.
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
	if Refused(err) {
		return nil
	}
	return err
}

// BridgeConn returns the raw conn to (remotePK, port), opened by the local visor with its
// own identity, so peer whitelists see the visor's PK. The caller owns the conn.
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

	// Header is 6 magic, 1 scheme, 33 PK and 2 port (LE) = 42 bytes. The visor's cmux matches
	// the magic and routes to the bridge handler.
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

	schemeName := [...]string{"dmsg", "skynet", "hv"}[min(int(scheme), 2)]
	rpcLogger := logging.MustGetLogger(fmt.Sprintf("%s://%s", schemeName, pkStr))
	return visorapi.NewRPCClient(rpcLogger, conn, visorapi.RPCPrefix, callTimeout()), nil
}

var (
	// NoCXO disables the CXO subscriber step in FetchServiceURL.
	NoCXO bool
	// NoRPC disables the RPC step in FetchServiceURL.
	NoRPC bool
	// NoDmsg disables the direct DMSG HTTP step in FetchServiceURL.
	NoDmsg bool
	// FetchSK, when set, is the secret key for the direct DMSG HTTP client. Otherwise see
	// resolveFetchIdentity.
	FetchSK cipher.SecKey
	// FetchConfigPath is a JSON config with the SK and optional dmsg bootstrap, keeping the
	// SK out of shell history. See FetchConfig.
	FetchConfigPath string
)

// FetchConfig is the --config identity and dmsg bootstrap file. It is compatible with a
// visor's skywire.json and ignores extra fields.
type FetchConfig struct {
	SK   cipher.SecKey    `json:"sk,omitempty"`
	PK   cipher.PubKey    `json:"pk,omitempty"`
	Dmsg dmsgc.DmsgConfig `json:"dmsg,omitempty"`
}

// RegisterFetchFlags adds the fetch-path flags. Call it from init() of any command using
// FetchServiceURL. There is no plain-HTTP step.
func RegisterFetchFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&NoCXO, "no-cxo", false, "skip CXO subscriber-cache step")
	cmd.Flags().BoolVar(&NoRPC, "no-rpc", false, "skip visor RPC (DmsgHTTP) step")
	cmd.Flags().BoolVar(&NoDmsg, "no-dmsg", false, "skip direct DMSG HTTP step")
	cmd.Flags().Var(&FetchSK, "sk",
		"secret key for the CLI-owned dmsg client (random if unset; prefer --config to avoid shell-history leak)")
	cmd.Flags().StringVar(&FetchConfigPath, "config", "",
		"path to a JSON file with the CLI's dmsg identity + bootstrap (see clirpc.FetchConfig)")
}

// resolveFetchIdentity picks the direct step's SK from --sk, --config, $DMSG_SK,
// $DMSGCURL_SK, then random. Servers come from --config, else dmsg.Prod.DmsgServers.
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

// DmsgURLForHTTP returns the DMSG URL for an HTTP service URL, or "" if unknown. It is
// exported so callers like cli log can avoid a plain-HTTP hop.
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

// cxoFeedForURL maps a service URL to its CXO (feed, path), ok=false if none. A new feed
// needs a publisher, a visor subscriber and a row here.
func cxoFeedForURL(rawURL string) (feed, path string, ok bool) {
	// TPD /metrics is the "tpd-metrics" feed. It has one leaf per day, so any window within
	// the published history is CXO-eligible.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/metrics") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/metrics") {
		days := queryParamInt(rawURL, "days", -1)
		if days >= 1 && days <= 30 {
			return "tpd-metrics", fmt.Sprintf("metrics/days/%d", days), true
		}
		return "", "", false
	}

	// TPD /uptimes is the "tpd-uptime" feed. Without a days param, read the 30d bucket, which
	// always contains today, and trim client-side.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/uptimes") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/uptimes") {
		// Only v3 carries timeline bitmaps. v1 and v2 gain nothing from CXO.
		if v := queryParam(rawURL, "v"); v == "v3" {
			// Honor &days=N (published 1, 7, 30), default 30. Online-filter callers pass days=1 to
			// avoid fetching daily bitmaps they never read.
			days := queryParamInt(rawURL, "days", 30)
			if days != 1 && days != 7 && days != 30 {
				days = 30
			}
			return "tpd-uptime", fmt.Sprintf("uptimes/days/%d", days), true
		}
		return "", "", false
	}

	// SD /api/services is the "sd-services" feed, read from the visor's existing
	// FeedSDServices snapshot.
	if isUnderBase(rawURL, deployment.Prod.ServiceDiscovery, "/api/services") ||
		isUnderBase(rawURL, deployment.Prod.ServiceDiscoveryDmsg, "/api/services") {
		if t := queryParam(rawURL, "type"); t != "" {
			return "sd-services", "type/" + t, true
		}
		return "", "", false
	}

	// per-key-stats is the "tpd-perkey" feed. Only the default (self-transports included)
	// table is published, so ?selfTransports= falls through to HTTP.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/all-transports/per-key-stats") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/all-transports/per-key-stats") {
		if queryParam(rawURL, "selfTransports") != "" {
			return "", "", false
		}
		return "tpd-perkey", "keys", true
	}

	// /all-transports/stats is "tpd-stats" path "network". Only the default variant is
	// published, so an explicit ?selfTransports= falls through to HTTP.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/all-transports/stats") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/all-transports/stats") {
		if queryParam(rawURL, "selfTransports") != "" {
			return "", "", false
		}
		return "tpd-stats", "network", true
	}

	// /metric (singular) is the daily aggregate, "tpd-stats" path "daily". Only the
	// statsDailyDays window is published, so other windows fall through to HTTP.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/metric") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/metric") {
		if days := queryParamInt(rawURL, "days", 30); days == 30 {
			return "tpd-stats", "daily", true
		}
		return "", "", false
	}

	// /version is "tpd-stats" path "versions". Only the unfiltered histogram is published, so
	// ?on= falls through to HTTP.
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/version") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/version") {
		if on := queryParam(rawURL, "on"); on != "" && on != "all" && on != "none" {
			return "", "", false
		}
		return "tpd-stats", "versions", true
	}

	// /all-transports is the "tpd-all-transports" feed. Callers send no selfTransports flag,
	// which TPD serves as "without self".
	if isUnderBase(rawURL, deployment.Prod.TransportDiscovery, "/all-transports") ||
		isUnderBase(rawURL, deployment.Prod.TransportDiscoveryDmsg, "/all-transports") {
		return "tpd-all-transports", "without-self", true
	}

	return "", "", false
}

// isUnderBase reports whether rawURL is exactly base+suffix, optionally with a query. A
// sub-path is a different endpoint and empty bases never match.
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

// queryParam returns a query value by name, or "" if absent or the URL does not parse.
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

// fetchViaDmsgDirect gets a dmsg:// URL without a visor.
func fetchViaDmsgDirect(flags *pflag.FlagSet, dmsgURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), max(45*time.Second, RequestTimeout))
	defer cancel()

	client, stop, err := DmsgDirectHTTPClient(ctx, flags, dmsgURL)
	if err != nil {
		return nil, err
	}
	defer stop()
	client.Timeout = max(30*time.Second, RequestTimeout)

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

// DmsgDirectHTTPClient is an HTTP client for dmsgURL's host with no visor; the caller
// stops it. It tries one dmsg client per server, as services have no discovery entry.
func DmsgDirectHTTPClient(ctx context.Context, flags *pflag.FlagSet, dmsgURL string) (*http.Client, func(), error) {
	// Keep these loggers quiet so debug chatter does not drown output. A dedicated master
	// logger avoids changing the global one.
	dmaster := logging.NewMasterLogger()
	dmaster.SetLevel(logging.ErrorLevel)
	dlog := dmaster.PackageLogger("cli:dmsg-fetch")

	pk, sk, servers, idSource := resolveFetchIdentity(flags)
	logger.Debugf("direct DMSG identity: pk=%s source=%s", pk, idSource)
	if len(servers) == 0 {
		return nil, nil, fmt.Errorf("no DMSG servers configured")
	}

	var dmsgClients []*dmsg.Client
	var closeFns []func()
	stop := func() {
		for _, closeFn := range closeFns {
			closeFn()
		}
	}
	destination := dmsg.ExtractPKFromDmsgAddr(dmsgURL)
	for _, server := range servers {
		dmsgDC, closeFn, err := dmsgclient.StartDmsgDirectWithServers(ctx, dlog, pk, sk, "", []*disc.Entry{&server}, 1, destination)
		if err != nil {
			dlog.WithError(err).Debug("Failed to start direct client for server, skipping...")
			continue
		}
		dmsgClients = append(dmsgClients, dmsgDC)
		closeFns = append(closeFns, closeFn)
	}

	if len(dmsgClients) == 0 {
		return nil, nil, fmt.Errorf("failed to connect to any DMSG servers")
	}
	return &http.Client{Transport: dmsgclient.NewFallbackRoundTripper(ctx, dmsgClients)}, stop, nil
}

// FetchCachedServiceURL is FetchServiceURL with a bbolt cache ("" cachefile disables). A
// stale entry is returned on failure with a warning, unless cacheFilesAge is 0.
func FetchCachedServiceURL(cmdFlags *pflag.FlagSet, cachefile, thisurl string, cacheFilesAge int) string {
	body, err := FetchCachedService(cmdFlags, cachefile, thisurl, cacheFilesAge)
	if err != nil {
		logger.Debugf("FetchCachedServiceURL: %v", err)
	}
	return body
}

// FetchCachedService is FetchCachedServiceURL with the error, for callers that
// must not show a failed fetch as an empty network.
func FetchCachedService(cmdFlags *pflag.FlagSet, cachefile, thisurl string, cacheFilesAge int) (string, error) {
	// For CXO-backed URLs the visor's CXO subscriber is already the cache, so skip the disk
	// cache here. It would only shadow fresh data with stale copies.
	if _, _, cxoBacked := cxoFeedForURL(thisurl); cxoBacked {
		body, err := FetchServiceURL(cmdFlags, thisurl)
		if err != nil {
			return "", fmt.Errorf("fetch %s: %w", thisurl, err)
		}
		return string(body), nil
	}

	cache := getCLICacheIfEnabled(cachefile)
	maxAge := time.Duration(cacheFilesAge) * time.Minute

	// Serve a fresh cache entry if we have one.
	if cache != nil {
		if e, ok := cache.Fresh(thisurl, maxAge); ok {
			return string(e.Body), nil
		}
	}

	// Fetch via the RPC → DMSG → HTTP chain.
	body, err := FetchServiceURL(cmdFlags, thisurl)
	if err != nil {
		// Return stale cache as a last resort, but never when cacheFilesAge is 0, which means
		// fresh data only.
		if cache != nil && cacheFilesAge > 0 {
			if e, ok := cache.Get(thisurl); ok {
				logger.Warnf("FetchCachedServiceURL: fresh fetch failed for %s; serving stale cache (data may be out of date)", thisurl)
				return string(e.Body), nil
			}
		}
		return "", fmt.Errorf("fetch %s: %w", thisurl, err)
	}

	// Write-through to cache for next call. Non-fatal on error.
	if cache != nil {
		if werr := cache.Put(thisurl, body); werr != nil {
			logger.Debugf("FetchCachedServiceURL: cache put failed for %s: %v", thisurl, werr)
		}
	}
	return string(body), nil
}

// IntegratedUptimeURL is TPD's uptimes URL with ?v=v3, fetched over CXO/DMSG and never
// from the deprecated uptime tracker. Empty tpdBase means prod.
func IntegratedUptimeURL(tpdBase string) string {
	return IntegratedUptimeURLDays(tpdBase, 30)
}

// IntegratedUptimeURLDays is IntegratedUptimeURL with days in {1,7,30}; others mean 30.
// Online-only callers should pass 1 to avoid over-fetching.
func IntegratedUptimeURLDays(tpdBase string, days int) string {
	if tpdBase == "" {
		tpdBase = deployment.Prod.TransportDiscovery
	}
	return fmt.Sprintf("%s/uptimes?v=v3&days=%d", strings.TrimRight(tpdBase, "/"), days)
}

// FetchIntegratedUptimes returns the v3 []VisorSummary JSON via the cached chain. "" means
// no online data and is not valid JSON.
func FetchIntegratedUptimes(cmdFlags *pflag.FlagSet, tpdBase, cachefile string, cacheFilesAge int) string {
	return FetchCachedServiceURL(cmdFlags, cachefile, IntegratedUptimeURL(tpdBase), cacheFilesAge)
}

// FetchIntegratedUptimesDays is FetchIntegratedUptimes with a days window. Online-only
// callers pass 1, since the 30-day payload can exceed the RPC DmsgHTTP timeout.
func FetchIntegratedUptimesDays(cmdFlags *pflag.FlagSet, tpdBase, cachefile string, cacheFilesAge, days int) string {
	return FetchCachedServiceURL(cmdFlags, cachefile, IntegratedUptimeURLDays(tpdBase, days), cacheFilesAge)
}

var (
	cliCacheOnce sync.Once
	cliCache     *clicache.Cache
)

// getCLICacheIfEnabled returns the shared bbolt cache if cachefile is non-empty (its path
// is unused). nil means caching is off or the DB would not open.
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

// FetchServiceURL tries the CXO cache, then visor DmsgHTTP RPC, then direct DMSG (only
// with --no-rpc). There is no plain-HTTP fallback.
func FetchServiceURL(cmdFlags *pflag.FlagSet, url string) ([]byte, error) {
	if RequestTimeout <= 0 {
		return fetchServiceSteps(cmdFlags, url)
	}
	return fetchWithin(RequestTimeout, func() ([]byte, error) {
		return fetchServiceSteps(cmdFlags, url)
	})
}

// fetchWithin gives up on fetch after limit. The fetch itself is left to end.
func fetchWithin(limit time.Duration, fetch func() ([]byte, error)) ([]byte, error) {
	type answer struct {
		body []byte
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		body, err := fetch()
		answered <- answer{body, err}
	}()
	select {
	case a := <-answered:
		return a.body, a.err
	case <-time.After(limit):
		return nil, fmt.Errorf("no answer within --timeout %s", limit)
	}
}

func fetchServiceSteps(cmdFlags *pflag.FlagSet, url string) ([]byte, error) {
	var lastErr error

	// Step 0 reads the CXO subscriber cache, a local read with no round-trip. A miss falls
	// through.
	if !NoCXO {
		if feed, path, ok := cxoFeedForURL(url); ok {
			if rpcClient, err := Client(cmdFlags); err == nil {
				resp, err := rpcClient.FetchCXO(visorapi.FetchCXOArgs{Feed: feed, Path: path})
				if err == nil && resp != nil && resp.Hit && len(resp.Body) > 0 {
					// Trace, not Debug, because the CLI logger runs at Debug and would pollute stdout of
					// ordinary read commands.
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

	// The visor's DmsgHTTP RPC needs a dmsg.Addr host, so map http URLs to dmsg:// first. If
	// there is no mapping, skip step 1.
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

	// Direct DMSG only with --no-rpc, since its discovery lookups hang for services that have
	// server entries.
	if !NoDmsg && NoRPC {
		dmsgURL := dmsgURLOf(url)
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

	// There is no plain-HTTP fallback, so a failed CXO and DMSG fetch errors below.

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("all fetch methods disabled or unavailable for %s", url)
}

// dmsgURLOf is the dmsg:// form of a service URL, or "" when none is known.
func dmsgURLOf(url string) string {
	if mapped := DmsgURLForHTTP(url); mapped != "" {
		return mapped
	}
	if isDmsgURL(url) {
		return url
	}
	return ""
}
