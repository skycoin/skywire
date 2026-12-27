// Package cliconfig cmd/skywire-cli/commands/config/gen.go c4-vis-cli
package cliconfig

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bitfield/script"
	coinCipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/androidenv"
	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cliout/cliconfig"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network"
	tspec "github.com/skycoin/skywire/pkg/transport/spec"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/util/pathutil"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/vpn"
)

// Default timeouts
const (
	servicesFetchTimeout = 15 * time.Second
)

// Default file permissions
const (
	configFilePerms = 0600
)

// RootCmd contains commands that interact with the config of local skywire-visor
var checkPKCmd = &cobra.Command{
	Use:   "check-pk <public-key>",
	Short: "check a skywire public key",
	Args:  cobra.ExactArgs(1), // Require exactly one argument
	Run: func(_ *cobra.Command, args []string) {
		if len(args) == 0 {
			return
		}
		var checkKey cipher.PubKey
		err := checkKey.Set(args[0])
		if err != nil {
			logger.WithError(err).Fatal("invalid public key ")
		}
		logger.Info("Valid public key: ", checkKey.String())
	},
}

// RootCmd contains commands that interact with the config of local skywire-visor
var genKeysCmd = &cobra.Command{
	Use:   "gen-keys",
	Short: "generate public / secret keypair",
	Run: func(cmd *cobra.Command, _ []string) {
		pk, sk := cipher.GenerateKeyPair()
		internal.Catch(cmd.Flags(), cliout.Print(cmd, cliconfig.Keypair{
			PublicKey: pk.String(), SecretKey: sk.String(),
		}))
	},
}

var pkFromSKCmd = &cobra.Command{
	Use:   "pk <secret-key-hex>",
	Short: "derive public key from a secret key",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		var sk cipher.SecKey
		if err := sk.Set(args[0]); err != nil {
			cmdutil.Eprintf("invalid secret key: %v\n", err) //nolint:errcheck,gosec
			cmdutil.Exit(1)
		}
		pk, err := sk.PubKey()
		if err != nil {
			cmdutil.Eprintf("failed to derive public key: %v\n", err) //nolint:errcheck,gosec
			cmdutil.Exit(1)
		}
		internal.Catch(cmd.Flags(), cliout.Print(cmd, cliconfig.Keypair{PublicKey: pk.Hex()}))
	},
}

var (
	envs       bool
	skyenvfile = resolveSkyenvFile()
)
var envfile string
var envfileOut string

func init() {
	var msg string
	//disable sorting, flags appear in the order shown here
	genConfigCmd.Flags().SortFlags = false
	RootCmd.AddCommand(genConfigCmd, genKeysCmd, pkFromSKCmd, checkPKCmd)

	// Output flags
	genConfigCmd.Flags().BoolVarP(&stdout, "stdout", "n", false, "write config to stdout")
	gHiddenFlags = append(gHiddenFlags, "stdout")
	genConfigCmd.Flags().BoolVarP(&squash, "squash", "N", false, "output config without whitespace or newlines")
	gHiddenFlags = append(gHiddenFlags, "squash")
	msg = "output config"
	if scriptExecString("${OUTPUT}") == "" {
		msg += ": " + skyenv.ConfigName
	}
	skyenvStringVarP(genConfigCmd.Flags(), &output, "out", "o", "${OUTPUT}", msg+"")
	genConfigCmd.Flags().BoolVarP(&hide, "hide", "w", false, "suppress config output to terminal")
	skyenvStringVar(genConfigCmd.Flags(), &walletCustody, "wallet-custody", "${WALLETCUSTODY}", "where the skycoin-web wallet keeps keys: browser|disk|remote")
	skyenvStringVar(genConfigCmd.Flags(), &walletDir, "wallet-dir", "${WALLETDIR}", "wallet dir for --wallet-custody=disk (a seed-wallet store, not per-coin)")
	skyenvStringVar(genConfigCmd.Flags(), &walletRemotePK, "wallet-remote", "${WALLETREMOTE}", "visor PK holding the wallets, for --wallet-custody=remote")
	skyenvBoolVar(genConfigCmd.Flags(), &noWallet, "no-wallet", "${NOWALLET:-false}", "do not serve the skycoin-web wallet frontend")
	gHiddenFlags = append(gHiddenFlags, "hide")
	genConfigCmd.Flags().BoolVarP(&envs, "envs", "q", false, "show the conf template (reflects flags passed)")
	genConfigCmd.Flags().StringVarP(&envfileOut, "envout", "Q", "", "write conf template to file (reflects flags passed)")

	// Config generation flags
	genConfigCmd.Flags().BoolVarP(&force, "force", "f", false, "remove pre-existing config")
	gHiddenFlags = append(gHiddenFlags, "force")
	genConfigCmd.Flags().BoolVarP(&regenerate, "regen", "r", false, "regenerate existing config and retain keys")
	genConfigCmd.Flags().BoolVarP(&retainHypervisors, "retainhv", "x", false, "retain existing hypervisors with regen")
	gHiddenFlags = append(gHiddenFlags, "retainhv")

	// Network and deployment flags
	skyenvArrayVarP(genConfigCmd.Flags(), &serviceConfURL, "url", "a", fmt.Sprintf("${SVCCONFADDR[@]-%s}", serviceConfURL), "services conf url\n\r")
	gHiddenFlags = append(gHiddenFlags, "url")
	// Deployment services are dmsg-only. --dmsghttp is the (default) behavior and
	// kept as a hidden no-op for back-compat; the former --http / --dual modes are
	// gone — plain HTTP to deployment services is no longer supported.
	skyenvBoolVarP(genConfigCmd.Flags(), &dmsgHTTP, "dmsghttp", "d", "${DMSGHTTP:-false}", "use only dmsg for skywire services, no http (this is the default)")
	gHiddenFlags = append(gHiddenFlags, "dmsghttp")
	skyenvStringVarP(genConfigCmd.Flags(), &dmsgHTTPPath, "dmsgconf", "D", "${DMSGCONF}", "dmsghttp config path")
	gHiddenFlags = append(gHiddenFlags, "dmsgconf")
	// Note: the historical `BESTPROTO=true` knob was a China-only
	// dmsghttp-fallback path that fired only when ipinfo.io reported
	// country=CN. The default dmsghttp+http fallback in service
	// resolution covers that case everywhere now, so the knob is
	// vestigial and removed in this revision. Operators who actually
	// need the China-only behavior should set DMSGHTTP=true +
	// DISABLEPUBLICAUTOCONN=true directly.
	genConfigCmd.Flags().BoolVar(&noFetch, "nofetch", false, "do not fetch the services from the service conf url")
	gHiddenFlags = append(gHiddenFlags, "nofetch")
	// SvcConfName integration not wired in.
	skyenvStringVarP(genConfigCmd.Flags(), &configServicePath, "svcconf", "S", "${SVCCONF}", "fallback service configuration file")
	gHiddenFlags = append(gHiddenFlags, "svcconf")
	genConfigCmd.Flags().Bool("nodefaults", false, "has no effect")
	genConfigCmd.Flags().MarkDeprecated("nodefaults", "it has no effect") //nolint:errcheck,gosec

	// DMSG flags
	skyenvIntVar(genConfigCmd.Flags(), &minDmsgSess, "minsess", "${MINDMSGSESS:-2}", "number of dmsg servers to connect to (0 = unlimited)")
	gHiddenFlags = append(gHiddenFlags, "minsess")

	// Transport flags
	skyenvBoolVarP(genConfigCmd.Flags(), &disablePublicAutoConn, "autoconn", "y", "${DISABLEPUBLICAUTOCONN:-false}", "disable autoconnect to public visors")
	gHiddenFlags = append(gHiddenFlags, "autoconn")
	skyenvBoolVarP(genConfigCmd.Flags(), &public, "public", "z", "${VISORISPUBLIC:-false}", "publicize visor in service discovery")
	gHiddenFlags = append(gHiddenFlags, "public")
	skyenvIntVar(genConfigCmd.Flags(), &stcprPort, "stcpr", "${STCPRPORT:-0}", "tcp transport listening port (0 = random / shared master port)")
	gHiddenFlags = append(gHiddenFlags, "stcpr")
	skyenvIntVar(genConfigCmd.Flags(), &sudphPort, "sudph", "${SUDPHPORT:-0}", "udp transport listening port (0 = random / shared master port)")
	gHiddenFlags = append(gHiddenFlags, "sudph")
	// Unified master transport port: one number carrying every transport type
	// (stcpr+WS on <port>/tcp, quic+sudph+wt+webrtc on <port>/udp, demuxed by
	// protocol). Per-type ports above override it. Visible because this is the
	// recommended way to expose a public visor behind a single firewall rule.
	skyenvIntVar(genConfigCmd.Flags(), &transportPort, "transport-port", "${TRANSPORTPORT:-0}", "shared master transport port for all transport types (0 = per-type ports)")
	skyenvIntVar(genConfigCmd.Flags(), &genMinHops, "min-hops", "${MINHOPS:-1}", "minimum hops per route (1 allows a direct route, 2 puts one visor in between, 0 turns routing off)")
	skyenvIntVar(genConfigCmd.Flags(), &arTransportLimit, "ar-transport-limit", "${ARTRANSPORTLIMIT:-0}", "address-resolver registration: >=0 = register (default), <0 = never register (no inbound direct transports); only the sign matters")
	skyenvBoolVar(genConfigCmd.Flags(), &noDirectTransports, "no-direct-transports", "${NODIRECTTRANSPORTS:-false}", "never create direct p2p transports; dmsg (relay) is still allowed")
	skyenvBoolVar(genConfigCmd.Flags(), &noDmsgServerTransports, "no-dmsg-server-transports", "${NODMSGSERVERTRANSPORTS:-false}", "do not keep a transport to each dmsg server the visor holds a session with")
	skyenvBoolVar(genConfigCmd.Flags(), &ptyRPCExec, "pty-rpc-exec", "${PTYRPCEXEC:-false}", "allow visor-RPC-initiated dmsgpty exec (control/jump node opt-in; off = closes a local privilege-escalation vector)")

	// Routing flags
	msg = "add route setup node PKs"
	if scriptExecArray("${ROUTESETUPPKS[@]}") != "" {
		msg += "\n\r"
	}
	skyenvArrayVar(genConfigCmd.Flags(), &routeSetupNodes, "routesetup", "${ROUTESETUPPKS[@]}", msg)
	gHiddenFlags = append(gHiddenFlags, "routesetup")
	msg = "add transport setup node PKs"
	if scriptExecArray("${TPSETUPPKS[@]}") != "" {
		msg += "\n\r"
	}
	skyenvArrayVar(genConfigCmd.Flags(), &transportSetupPKs, "tpsetup", "${TPSETUPPKS[@]}", msg)
	gHiddenFlags = append(gHiddenFlags, "tpsetup")
	skyenvBoolVar(genConfigCmd.Flags(), &cascadeRouteSetup, "cascade", "${CASCADE:-false}", "opt into source-driven cascade route setup (default: legacy setup-node path)")
	skyenvStringVar(genConfigCmd.Flags(), &policyPerDial, "policy", "${POLICYPERDIAL}", "per-dial routing policy: preset:<name> (e.g. preset:adaptive), @/path/policy.star, @/path/policy.wasm, inline Starlark, or empty for built-in defaults")
	gHiddenFlags = append(gHiddenFlags, "policy")
	genConfigCmd.Flags().BoolVar(&snConfig, "sn", false, "generate config for route setup node")
	gHiddenFlags = append(gHiddenFlags, "sn")
	genConfigCmd.Flags().BoolVar(&dmsgDiscConfig, "dmsgdisc", false, "generate config for dmsg-discovery service")
	gHiddenFlags = append(gHiddenFlags, "dmsgdisc")
	genConfigCmd.Flags().BoolVar(&dmsgSrvConfig, "dmsgsrv", false, "generate config for dmsg-server service")
	gHiddenFlags = append(gHiddenFlags, "dmsgsrv")
	genConfigCmd.Flags().BoolVar(&tpdConfig, "tpd", false, "generate config for transport-discovery service")
	gHiddenFlags = append(gHiddenFlags, "tpd")
	genConfigCmd.Flags().BoolVar(&sdConfig, "sd", false, "generate config for service-discovery service")
	gHiddenFlags = append(gHiddenFlags, "sd")
	genConfigCmd.Flags().BoolVar(&arConfig, "ar", false, "generate config for address-resolver service")
	gHiddenFlags = append(gHiddenFlags, "ar")
	genConfigCmd.Flags().BoolVar(&rfConfig, "rf", false, "generate config for route-finder service")
	gHiddenFlags = append(gHiddenFlags, "rf")
	skyenvBoolVar(genConfigCmd.Flags(), &enableCalculateRoutes, "calculate-routes", "${CALCULATEROUTES:-false}", "enable local route calculation")
	gHiddenFlags = append(gHiddenFlags, "calculate-routes")
	skyenvBoolVar(genConfigCmd.Flags(), &enableFlightRecorder, "flight-recorder", "${FLIGHTRECORDER:-false}", "keep a rolling execution trace for stall diagnosis")
	gHiddenFlags = append(gHiddenFlags, "flight-recorder")
	skyenvBoolVar(genConfigCmd.Flags(), &enableMuxFEC, "mux-fec", "${MUXFEC:-false}", "forward error correction on mux routes")
	gHiddenFlags = append(gHiddenFlags, "mux-fec")
	skyenvBoolVar(genConfigCmd.Flags(), &hvUIDisable, "hv-ui-disable", "${HVUIDISABLE:-false}", "run the hypervisor without its web UI")
	gHiddenFlags = append(gHiddenFlags, "hv-ui-disable")
	skyenvStringVar(genConfigCmd.Flags(), &logHookLevel, "log-hook-level", "${LOGHOOKLEVEL}", "most verbose level kept for /debug/log (info when empty)")
	gHiddenFlags = append(gHiddenFlags, "log-hook-level")
	skyenvStringVar(genConfigCmd.Flags(), &logServerAddr, "log-server-addr", "${LOGSERVERADDR}", "also serve the log server on this local address, without auth")
	gHiddenFlags = append(gHiddenFlags, "log-server-addr")
	skyenvStringVar(genConfigCmd.Flags(), &ptySSHListen, "pty-ssh-listen", "${PTYSSHLISTEN}", "direct TCP pty listener address")
	gHiddenFlags = append(gHiddenFlags, "pty-ssh-listen")
	skyenvBoolVar(genConfigCmd.Flags(), &ptyPersist, "pty-persist", "${PTYPERSIST:-false}", "keep pty sessions alive across a client disconnect")
	gHiddenFlags = append(gHiddenFlags, "pty-persist")
	skyenvBoolVar(genConfigCmd.Flags(), &noDmsgscp, "no-dmsgscp", "${NODMSGSCP:-false}", "do not serve files over dmsgscp")
	gHiddenFlags = append(gHiddenFlags, "no-dmsgscp")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgscpRoot, "dmsgscp-root", "${DMSGSCPROOT}", "directory dmsgscp serves (local/scp-root when empty)")
	gHiddenFlags = append(gHiddenFlags, "dmsgscp-root")
	skyenvBoolVar(genConfigCmd.Flags(), &noStats, "no-stats", "${NOSTATS:-false}", "do not keep or publish local telemetry")
	gHiddenFlags = append(gHiddenFlags, "no-stats")
	skyenvIntVar(genConfigCmd.Flags(), &statsRetention, "stats-retention", "${STATSRETENTION:-0}", "days of local telemetry to keep (30 when 0)")
	gHiddenFlags = append(gHiddenFlags, "stats-retention")
	skyenvStringVar(genConfigCmd.Flags(), &memoryLimit, "memory-limit", "${MEMORYLIMIT}", "Go memory limit of the visor, none, auto or a size like 256MiB (none when empty)")
	gHiddenFlags = append(gHiddenFlags, "memory-limit")
	skyenvIntVar(genConfigCmd.Flags(), &autoconnMaxTotal, "autoconn-max-total", "${AUTOCONNMAXTOTAL:--1}", "cap on transports autoconnect dials of all types, 0 for no cap (-1 leaves it as it was)")
	gHiddenFlags = append(gHiddenFlags, "autoconn-max-total")
	skyenvIntVar(genConfigCmd.Flags(), &autoconnSiteLinks, "autoconn-site-links", "${AUTOCONNSITELINKS:--1}", "transports kept between two sites, 0 for no limit (-1 leaves the default of 2)")
	gHiddenFlags = append(gHiddenFlags, "autoconn-site-links")
	skyenvStringVar(genConfigCmd.Flags(), &autoconnMaxPerType, "autoconn-max-per-type", "${AUTOCONNMAXPERTYPE}", "cap on transports autoconnect dials per type, like sudph=40,webrtc=10")
	gHiddenFlags = append(gHiddenFlags, "autoconn-max-per-type")

	// Hypervisor and security flags
	skyenvBoolVarP(genConfigCmd.Flags(), &hypervisor, "ishv", "i", "${ISHYPERVISOR:-false}", "local hypervisor configuration")
	skyenvStringVar(genConfigCmd.Flags(), &hvDeskAddr, "hvdeskaddr", "${HVDESKADDR}", "hypervisor desk address: where the wasm-visor hypervisor UI is served, beside the dashboard on hvaddr (default 127.0.0.1:8010)")
	gHiddenFlags = append(gHiddenFlags, "hvdeskaddr")
	msg = "list of public keys to add as hypervisor"
	if scriptExecArray("${HYPERVISORPKS[@]}") != "" {
		msg += "\n\r"
	}
	skyenvArrayVarP(genConfigCmd.Flags(), &hypervisorPKs, "hvpks", "j", "${HYPERVISORPKS[@]}", msg)
	skyenvArrayVar(genConfigCmd.Flags(), &wsPeers, "ws-peer", "${WSPEERS[@]}", "peers to hold a WebSocket transport to, <pk>@<ws(s)://host[:port]/path>, comma-separated — pins each in transport.ws_table and makes it a persistent transport (no address-resolver lookup; the address is the one given)")
	genConfigCmd.Flags().BoolVarP(&disableAuth, "noauth", "c", false, "disable authentication for hypervisor UI")
	gHiddenFlags = append(gHiddenFlags, "noauth")
	genConfigCmd.Flags().BoolVarP(&enableAuth, "auth", "e", false, "enable auth on hypervisor UI")
	gHiddenFlags = append(gHiddenFlags, "auth")
	skyenvBoolVar(genConfigCmd.Flags(), &enablePKEndpoint, "pk-endpoint", "${ENABLEPKENDPOINT:-false}", "expose unauthenticated GET /api/pk on the hypervisor (skybian / Arch-ARM image builds set this)")
	gHiddenFlags = append(gHiddenFlags, "pk-endpoint")

	// Dmsgpty and survey whitelist flags
	msg = "add dmsgpty whitelist PKs"
	if scriptExecArray("${DMSGPTYPKS[@]}") != "" {
		msg += "\n\r"
	}
	skyenvArrayVar(genConfigCmd.Flags(), &dmsgptyWlPKs, "dmsgpty", "${DMSGPTYPKS[@]}", msg)
	msg = "add survey whitelist PKs"
	if scriptExecArray("${SURVEYPKS[@]}") != "" {
		msg += "\n\r"
	}

	skyenvArrayVar(genConfigCmd.Flags(), &surveyWhitelistPKs, "survey", "${SURVEYPKS[@]}", msg)
	gHiddenFlags = append(gHiddenFlags, "survey")

	// App flags
	skyenvBoolVarP(genConfigCmd.Flags(), &displayNodeIP, "publicip", "l", "${DISPLAYNODEIP:-false}", "display visor ip in service discovery")
	gHiddenFlags = append(gHiddenFlags, "publicip")
	genConfigCmd.Flags().BoolVarP(&addExampleApps, "example-apps", "m", false, "add example apps to the config")
	gHiddenFlags = append(gHiddenFlags, "example-apps")
	skyenvBoolVar(genConfigCmd.Flags(), &externalApps, "external-apps", "${EXTERNALAPPS:-false}", "configure launcher apps as external processes")
	gHiddenFlags = append(gHiddenFlags, "external-apps")
	skyenvStringVarP(genConfigCmd.Flags(), &disableApps, "disableapps", "g", "${DISABLEAPPS}", "comma separated list of apps to disable")
	gHiddenFlags = append(gHiddenFlags, "disableapps")
	skyenvStringVar(genConfigCmd.Flags(), &binPath, "binpath", "${BINPATH}", "set bin_path for visor native apps")
	gHiddenFlags = append(gHiddenFlags, "binpath")
	skyenvBoolVarP(genConfigCmd.Flags(), &vpnServerEnable, "servevpn", "v", "${VPNSERVER:-true}", "autostart vpn server")
	skyenvBoolVar(genConfigCmd.Flags(), &vpnRouterEnable, "servevpnrouter", "${VPNROUTER:-false}", "autostart the vpn router (LAN/WiFi gateway that NATs into the vpn-client tunnel; needs --vpnrouter-lan-ifc)")
	skyenvStringVar(genConfigCmd.Flags(), &vpnRouterLanIfc, "vpnrouter-lan-ifc", "${VPNROUTERLANIFC}", "downstream LAN/WiFi interface the vpn router serves (e.g. eth1 or wlan0)")
	skyenvStringVar(genConfigCmd.Flags(), &vpnRouterSubnet, "vpnrouter-subnet", "${VPNROUTERSUBNET}", "vpn router gateway+subnet as <gateway-ip>/<prefix> (default 192.168.42.1/24)")
	skyenvBoolVar(genConfigCmd.Flags(), &vpnRouterWifi, "vpnrouter-wifi", "${VPNROUTERWIFI:-false}", "vpn router WiFi-out: run hostapd (AP) on the downstream interface")
	skyenvStringVar(genConfigCmd.Flags(), &vpnRouterSSID, "vpnrouter-ssid", "${VPNROUTERSSID}", "vpn router WiFi SSID (with --vpnrouter-wifi)")
	skyenvStringVar(genConfigCmd.Flags(), &vpnRouterPassphrase, "vpnrouter-passphrase", "${VPNROUTERPASSPHRASE}", "vpn router WiFi WPA2 passphrase, 8–63 chars (with --vpnrouter-wifi)")
	skyenvStringVar(genConfigCmd.Flags(), &vpnRouterBand, "vpnrouter-band", "${VPNROUTERBAND}", "vpn router WiFi band: 2.4 or 5 (default 2.4)")
	skyenvIntVar(genConfigCmd.Flags(), &vpnRouterChannel, "vpnrouter-channel", "${VPNROUTERCHANNEL:-0}", "vpn router WiFi channel (0 = default for the band)")
	skyenvStringVar(genConfigCmd.Flags(), &vpnRouterCountry, "vpnrouter-country", "${VPNROUTERCOUNTRY}", "vpn router WiFi regulatory country code (default US)")
	skyenvBoolVar(genConfigCmd.Flags(), &vpnRouterOpenWiFi, "vpnrouter-open", "${VPNROUTEROPEN:-false}", "vpn router WiFi: allow an open (passphrase-less) network")
	skyenvBoolVar(genConfigCmd.Flags(), &vpnRouterMeshGW, "vpnrouter-mesh-gateway", "${VPNROUTERMESHGW:-false}", "vpn router: also act as a mesh gateway (resolve *.dmsg / *.skynet for clients)")
	skyenvStringVar(genConfigCmd.Flags(), &vpnRouterMeshGWCIDR, "vpnrouter-mesh-gateway-cidr", "${VPNROUTERMESHGWCIDR}", "vpn router mesh-gateway synthetic-IP pool (default 100.64.0.0/16)")
	skyenvBoolVar(genConfigCmd.Flags(), &vpnRouterMeshTLS, "vpnrouter-mesh-gateway-tls", "${VPNROUTERMESHTLS:-false}", "vpn router mesh gateway: TLS-MITM HTTPS to *.dmsg/*.skynet (clients must trust the generated CA)")
	gHiddenFlags = append(gHiddenFlags, "servevpn")

	// VPN flags
	// VPN client killswitch is handled as string for cobra flag compatibility.
	skyenvStringVar(genConfigCmd.Flags(), &setVPNClientKillswitch, "killsw", "${VPNKS}", "vpn client killswitch")
	gHiddenFlags = append(gHiddenFlags, "killsw")
	skyenvStringVar(genConfigCmd.Flags(), &addVPNClientSrv, "addvpn", "${ADDVPNPK}", "set vpn server public key for vpn client")
	gHiddenFlags = append(gHiddenFlags, "addvpn")
	skyenvArrayVar(genConfigCmd.Flags(), &addVPNServerWhitelist, "vpnwl", "${VPNSERVERWL[@]}", "vpn server whitelist (comma separated; empty allows all)")
	skyenvStringVar(genConfigCmd.Flags(), &setVPNServerSecure, "secure", "${VPNSEVERSECURE}", "true (default) keeps vpn clients out of the local network of the vpn server, false lets them reach it")
	gHiddenFlags = append(gHiddenFlags, "secure")
	skyenvStringVar(genConfigCmd.Flags(), &setVPNServerNetIfc, "netifc", "${VPNSEVERNETIFC}", "VPN Server network interface (detected: "+getInterfaceNames()+")")
	gHiddenFlags = append(gHiddenFlags, "netifc")

	// Proxy flags
	skyenvStringVar(genConfigCmd.Flags(), &addSkysocksClientSrv, "proxyclientpk", "${PROXYCLIENTPK}", "set server public key for proxy client")
	gHiddenFlags = append(gHiddenFlags, "proxyclientpk")
	skyenvBoolVar(genConfigCmd.Flags(), &enableProxyClientAutostart, "startproxyclient", "${STARTPROXYCLIENT:-false}", "autostart proxy client")
	gHiddenFlags = append(gHiddenFlags, "startproxyclient")
	skyenvBoolVar(genConfigCmd.Flags(), &proxyServerEnable, "serveproxy", "${PROXYSERVER:-true}", "autostart proxy server")
	skyenvArrayVar(genConfigCmd.Flags(), &proxyServerWhitelist, "proxywl", "${PROXYSERVERWL[@]}", "proxy server whitelist (comma separated; empty allows all)")

	// Embedded resolving-proxy flags. Browsers point a single SOCKS5
	// at the dmsgweb listener and `.dmsg` / `.skynet` URLs resolve.
	// When both are enabled, the runtime auto-chains dmsgweb's
	// upstream → skynetweb so one entry covers both TLDs.
	skyenvBoolVar(genConfigCmd.Flags(), &enableDmsgWeb, "dmsgweb", "${DMSGWEB:-false}", "enable embedded .dmsg resolving SOCKS5 proxy on 127.0.0.1:4445")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgWebSecretKey, "dmsgweb-sk", "${DMSGWEBSK}", "run the embedded resolver under THIS secret key instead of the visor's, attached in-process (for a key a deployment already knows, e.g. a survey whitelist)")
	skyenvBoolVar(genConfigCmd.Flags(), &enableSkynetWeb, "skynetweb", "${SKYNETWEB:-false}", "enable embedded .skynet resolving SOCKS5 proxy on 127.0.0.1:4446")
	skyenvStringVar(genConfigCmd.Flags(), &wispUpstreamSOCKS, "wisp-socks", "${WISPSOCKS}", "SOCKS5 proxy the embedded Wisp server (browser visor only) carries streams over (default: the local skysocks-client)")
	skyenvBoolVar(genConfigCmd.Flags(), &enableSkymailBridge, "skymail-bridge", "${SKYMAILBRIDGE:-false}", "enable SMTP to skywire bridge on 127.0.0.1:1025")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgWebUpstreamSOCKS, "dmsgweb-upstream", "${DMSGWEBUPSTREAM}", "upstream SOCKS5 for non .dmsg traffic (empty chains to skynetweb, direct dials it directly, none refuses it)")
	gHiddenFlags = append(gHiddenFlags, "dmsgweb-upstream")
	skyenvStringVar(genConfigCmd.Flags(), &skynetWebUpstreamSOCKS, "skynetweb-upstream", "${SKYNETWEBUPSTREAM}", "upstream SOCKS5 for non .skynet traffic (empty chains to skysocks-client when it autostarts, direct dials it directly, none refuses it)")
	gHiddenFlags = append(gHiddenFlags, "skynetweb-upstream")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgWebProxyAddr, "dmsgweb-addr", "${DMSGWEBADDR}", "host the .dmsg SOCKS5 proxy binds to (empty=127.0.0.1; 0.0.0.0 or a LAN IP to serve the LAN)")
	gHiddenFlags = append(gHiddenFlags, "dmsgweb-addr")
	skyenvStringVar(genConfigCmd.Flags(), &skynetWebProxyAddr, "skynetweb-addr", "${SKYNETWEBADDR}", "host the .skynet SOCKS5 proxy binds to (empty=127.0.0.1; 0.0.0.0 or a LAN IP to serve the LAN)")
	skyenvStringVar(genConfigCmd.Flags(), &resolverCA, "resolver-ca", "${RESOLVERCA}", "directory with ca.crt and ca.key from \"skywire cli resolver ca gen\": both resolvers terminate HTTPS for .dmsg and .skynet with it (browsers must trust ca.crt)")
	skyenvBoolVar(genConfigCmd.Flags(), &skyDNSEnable, "skydns", fmt.Sprintf("${SKYDNS:-%t}", skyDNSDefault()), "autostart skydns: .dmsg and .skynet names for every program on this host (on by default where systemd-resolved runs and the config is made as root; elsewhere it needs CAP_NET_ADMIN and edits /etc/resolv.conf)")
	gHiddenFlags = append(gHiddenFlags, "skynetweb-addr")
	// Additional resolving proxies beyond the two above — each its own port,
	// bind address and (for a dmsg one) its own dmsg identity. The two
	// singular blocks stay the primaries; this only adds.
	skyenvArrayVar(genConfigCmd.Flags(), &extraResolvers, "resolvers", "${RESOLVERS[@]}", "additional resolving proxies; CSV of <kind>:<port>[;name=|addr=|suffix=|sk=|upstream=|chain=|alias=]")
	gHiddenFlags = append(gHiddenFlags, "resolvers")

	// Browse-origin flags: the loopback real-origin browse proxy also serves the
	// warning-free HTTPS proxy-status pages (status-<surface>.<suffix>) when a real
	// wildcard cert for *.<suffix> is supplied. Enabled by default (loopback-only).
	skyenvBoolVar(genConfigCmd.Flags(), &noBrowseOrigin, "no-browse-origin", "${NOBROWSEORIGIN:-false}", "do not serve the loopback real-origin browse proxy / HTTPS proxy-status pages (status-<surface>.<suffix>)")
	skyenvStringVar(genConfigCmd.Flags(), &browseOriginSuffix, "browse-suffix", "${BROWSESUFFIX}", fmt.Sprintf("browse-origin domain suffix (leading dot) for the loopback browse proxy + HTTPS proxy-status pages. Empty = deployment default (%q)", deployment.Prod.BrowseOriginSuffix))
	skyenvStringVar(genConfigCmd.Flags(), &browseOriginTLSCert, "browse-tls-cert", "${BROWSETLSCERT}", "PEM cert for the browse-origin listener — a real wildcard cert for *.<browse-suffix> so status-<surface>.<suffix> loads over warning-free HTTPS. Requires --browse-tls-key; empty = plain HTTP on loopback")
	gHiddenFlags = append(gHiddenFlags, "browse-tls-cert")
	skyenvStringVar(genConfigCmd.Flags(), &browseOriginTLSKey, "browse-tls-key", "${BROWSETLSKEY}", "PEM key paired with --browse-tls-cert")
	gHiddenFlags = append(gHiddenFlags, "browse-tls-key")

	// Skychat flags
	skyenvBoolVar(genConfigCmd.Flags(), &skychatEnable, "servechat", "${SKYCHAT:-true}", "autostart skychat")
	skyenvStringVar(genConfigCmd.Flags(), &skychatAddr, "chataddr", "${SKYCHATADDR:-"+skyenv.SkychatAddr+"}", "skychat local address")
	gHiddenFlags = append(gHiddenFlags, "chataddr")
	skyenvBoolVar(genConfigCmd.Flags(), &skychatPairEnable, "servechatpair", "${SKYCHATPAIR:-true}", "skychat pair RPC channel (required for group chat)")
	gHiddenFlags = append(gHiddenFlags, "servechatpair")
	// Visible, unlike the other two: it is the one skychat knob that takes
	// something away (the local UI on --chataddr), so an operator has to be
	// able to find it without reading the source.
	skyenvBoolVar(genConfigCmd.Flags(), &skychatPortless, "chatportless", "${SKYCHATPORTLESS:-false}", "run skychat with no TCP port; reach its UI only through the hypervisor")

	// Skycoin embedded apps. Default-off for both — operator opts in
	// per-app via these flags or via SKYENV. The wallet's user-drop
	// (SKYCOINWEBUSER) is the security-critical knob: the wallet
	// touches the operator's ~/.skycoin/wallets dir, so when the
	// visor itself runs as _skywire the wallet should be configured
	// to drop to the operator's UID.
	skyenvBoolVar(genConfigCmd.Flags(), &skycoinDaemonEnable, "skycoind", "${SKYCOIND:-false}", "autostart skycoin daemon (legacy single instance)")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinDaemonFiber, "skycoindfiber", "${SKYCOIND_FIBER_TOML}", "legacy FIBER_TOML path (single instance)")
	gHiddenFlags = append(gHiddenFlags, "skycoindfiber")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinDaemonAPISets, "skycoindapi", "${SKYCOIND_API_SETS}", "legacy api sets (single instance)")
	gHiddenFlags = append(gHiddenFlags, "skycoindapi")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinDaemonUser, "skycoindUSER", "${SKYCOIND_USER}", "skycoin daemon UID (applies to every instance)")
	gHiddenFlags = append(gHiddenFlags, "skycoindUSER")
	// Multi-instance: SKYCOIND_INSTANCES is a bash array. Entries
	// are either the literal "skycoin" (built-in defaults, no
	// FIBER_TOML override) or a path to a fiber.toml. scriptExecArray
	// expands ${VAR[@]} into a CSV string here; gen splits on commas
	// at render time and emits one AppConfig per entry with auto-
	// allocated --port (base 6420 +2N) and --data-dir.
	skyenvArrayVar(genConfigCmd.Flags(), &skycoinDaemonInstances, "skycoindinstances", "${SKYCOIND_INSTANCES[@]}", "skycoin daemon instances (comma separated; skycoin or fiber.toml path)")
	gHiddenFlags = append(gHiddenFlags, "skycoindinstances")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinDaemonFlags, "skycoindflags", "${SKYCOIND_FLAGS}", "extra flags appended to every skycoin daemon (port and data dir auto allocated)")
	gHiddenFlags = append(gHiddenFlags, "skycoindflags")
	skyenvArrayVar(genConfigCmd.Flags(), &coinNodes, "coin-nodes", "${COIN_NODES[@]}", "fibercoin nodes to forward over dmsg + advertise (type=coin); CSV of local_addr[@dmsg_port]")
	gHiddenFlags = append(gHiddenFlags, "coin-nodes")
	// A browser visor runs the wallet by default, with its files in the tab's
	// persistent filesystem and no port: the dashboard is its only page.
	swOn, swAddr, swWallet := "false", "127.0.0.1:8002", ""
	if skyenv.OS == "js" {
		swOn, swAddr, swWallet = "true", skycoinWebNoPort, skyenv.SkywirePath+"/wallets"
	}
	skyenvBoolVar(genConfigCmd.Flags(), &skycoinWebEnable, "skycoinweb", "${SKYCOINWEB:-"+swOn+"}", "autostart skycoin web wallet (thin client)")
	// 8002 to avoid colliding with skychat's default at 127.0.0.1:8001.
	// Both apps' upstream defaults happen to be 8001; skychat got there
	// first in skywire so skycoin-web shifts up by one. Operator can
	// override via SKYCOINWEBADDR or the universal settings panel.
	skyenvStringVar(genConfigCmd.Flags(), &skycoinWebAddr, "skycoinwebaddr", "${SKYCOINWEBADDR:-"+swAddr+"}", "skycoin web bind address (host:port), or "+skycoinWebNoPort+" for no port")
	gHiddenFlags = append(gHiddenFlags, "skycoinwebaddr")
	// SKYCOINWEBNODES is a bash array (multiple node URLs supported
	// — one per fibercoin the wallet is meant to multi-coin-browse).
	// scriptExecArray expands ${VAR[@]} into a CSV string here; we
	// re-split on commas at AppConfig render time and emit repeated
	// --node-url flags as skycoin-web's StringArrayVar expects.
	skyenvArrayVar(genConfigCmd.Flags(), &skycoinWebNodeURLs, "skycoinwebnodes", "${SKYCOINWEBNODES[@]}", "node URLs the skycoin web wallet talks to (comma separated)")
	gHiddenFlags = append(gHiddenFlags, "skycoinwebnodes")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinWebWalletDir, "skycoinwebwallet", "${SKYCOINWEBWALLET:-"+swWallet+"}", "skycoin web wallet dir override")
	gHiddenFlags = append(gHiddenFlags, "skycoinwebwallet")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinWebElectrum, "skycoinwebelectrum", "${SKYCOINWEBELECTRUM}", "skycoin web electrum servers (comma separated), default, or none")
	gHiddenFlags = append(gHiddenFlags, "skycoinwebelectrum")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinWebUser, "skycoinwebuser", "${SKYCOINWEBUSER}", "skycoin web UID (empty inherits visor UID)")
	gHiddenFlags = append(gHiddenFlags, "skycoinwebuser")

	// Reward address
	skyenvStringVar(genConfigCmd.Flags(), &rewardSkyAddr, "rewardaddr", "${REWARDSKYADDR}", "reward account xpub (BIP44, account level)")
	skyenvStringVar(genConfigCmd.Flags(), &alertEmail, "alert-email", "${ALERTEMAIL}", "email address(es), comma separated, to alert when a watched visor goes offline")

	// Path and environment flags
	genConfigCmd.Flags().StringVarP(&selectedOS, "os", "k", skyenv.OS, "(linux / mac / win) paths")
	gHiddenFlags = append(gHiddenFlags, "os")
	if skyenv.OS == "win" {
		pText = "use .msi installation path: "
	}
	if skyenv.OS == "linux" {
		pText = "use path for package: "
	}
	if skyenv.OS == "mac" {
		pText = "use mac installation path: "
	}
	skyenvBoolVarP(genConfigCmd.Flags(), &pkgEnv, "pkg", "p", "${PKGENV:-false}", pText+skyenv.SkywirePath+"")
	homepath := visorconfig.HomePath()
	if homepath != "" {

		skyenvBoolVarP(genConfigCmd.Flags(), &usrEnv, "user", "u", "${USRENV:-false}", "use paths for user space: "+homepath+"")
	}
	skyenvStringVar(genConfigCmd.Flags(), &logLevel, "loglvl", "${LOGLVL:-info}", "level of logging in config")
	gHiddenFlags = append(gHiddenFlags, "loglvl")

	// Secret key flag
	if scriptExecString("${SK:-0000000000000000000000000000000000000000000000000000000000000000}") != "0000000000000000000000000000000000000000000000000000000000000000" {
		skyenvKeyErr = sk.Set(scriptExecString("${SK:-0000000000000000000000000000000000000000000000000000000000000000}"))
	}
	genConfigCmd.Flags().VarP(&sk, "sk", "s", "a random key is generated if unspecified\n\r")
	gHiddenFlags = append(gHiddenFlags, "sk")

	// Version and misc flags
	skyenvStringVar(genConfigCmd.Flags(), &ver, "version", "${VERSION}", "custom version testing override")
	gHiddenFlags = append(gHiddenFlags, "version")

	// Advanced tuning flags (visible with --all)
	skyenvStringVar(genConfigCmd.Flags(), &hvHTTPAddr, "hvaddr", "${HVHTTPADDR}", "hypervisor HTTP address (empty = "+skyenv.DefaultHypervisorHTTPAddr+")")
	gHiddenFlags = append(gHiddenFlags, "hvaddr")
	skyenvArrayVar(genConfigCmd.Flags(), &stunServers, "stun", "${STUNSERVERS[@]}", "comma-separated list of STUN servers")
	skyenvArrayVar(genConfigCmd.Flags(), &onlyDmsgServers, "dmsg-servers", "${DMSGSERVERS[@]}", "use only these dmsg servers, comma-separated <pk>@<ip:port>; the visor connects to no other")
	gHiddenFlags = append(gHiddenFlags, "stun")
	skyenvStringVar(genConfigCmd.Flags(), &shutdownTimeout, "timeout", "${SHUTDOWNTIMEOUT}", "graceful shutdown timeout (e.g. 10s)")
	gHiddenFlags = append(gHiddenFlags, "timeout")
	skyenvStringVar(genConfigCmd.Flags(), &publicVisorRegTimeout, "regtimeout", "${REGTIMEOUT}", "public visor registration timeout (e.g. 10m)")
	gHiddenFlags = append(gHiddenFlags, "regtimeout")
	skyenvIntVar(genConfigCmd.Flags(), &publicVisorMaxTransports, "maxtransports", "${MAXTRANSPORTS:-0}", "public visor: stop advertising in service discovery above N distinct peers (soft limit, closes nothing)")
	gHiddenFlags = append(gHiddenFlags, "maxtransports")
	skyenvStringVar(genConfigCmd.Flags(), &cliAddr, "cliaddr", "${CLIADDR}", "CLI RPC address (e.g. 0.0.0.0:3435 for Docker)")
	gHiddenFlags = append(gHiddenFlags, "cliaddr")

	// Embedded LAN/WAN DMSG server. Always on whenever ISHYPERVISOR=true
	// — "I'm a hypervisor" implies "I provide DMSG to my managed
	// visors". The previous LANDMSG=true toggle was redundant in the
	// 99% case (operators set it precisely because they had also set
	// ISHYPERVISOR=true) and confusing in the 1% case (HA pair where
	// the use case for one-but-not-the-other turned out to be
	// imaginary — running two LAN-DMSG servers across two hypervisors
	// is fine, managed visors just see two relay options).
	//
	// Operators who actually want hypervisor-without-LAN-DMSG can
	// hand-edit /opt/skywire/skywire.json to drop the
	// hypervisor.lan_dmsg_server.enable boolean.
	skyenvIntVar(genConfigCmd.Flags(), &lanDmsgPort, "lan-dmsg-port", "${LANDMSGPORT:-0}", "embedded DMSG server TCP port (0 = OS-assigned at runtime; pin via LANDMSGPORT for stable WAN reachability)")
	gHiddenFlags = append(gHiddenFlags, "lan-dmsg-port")
	skyenvStringVar(genConfigCmd.Flags(), &lanDmsgPublicAddress, "lan-dmsg-public", "${LANDMSGPUBLIC}", "embedded DMSG server WAN-reachable address (host:port; requires port-forward)")
	gHiddenFlags = append(gHiddenFlags, "lan-dmsg-public")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgServerConf, "dmsg-server-conf", "${DMSGSERVERCONF}", "run the dmsg server from this standalone dmsg-server config file inside the visor (replaces a separate dmsg server unit)")
	gHiddenFlags = append(gHiddenFlags, "dmsg-server-conf")
	skyenvBoolVar(genConfigCmd.Flags(), &dmsgServerOwnKey, "dmsg-server", "${DMSGSERVER:-false}", "run a dmsg server inside the visor on the visor's OWN key, sharing its transport port")
	gHiddenFlags = append(gHiddenFlags, "dmsg-server")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgServerPublicAddr, "dmsg-server-public", "${DMSGSERVERPUBLIC}", "address that in-visor dmsg server advertises (host:port); empty advertises whatever its listener resolves to")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgServerWSTLSAddr, "dmsg-server-ws-tls", "${DMSGSERVERWSTLS}", "address (\":443\") where the in-visor dmsg server self-terminates TLS for its wss front via Let's Encrypt; empty leaves TLS to a reverse proxy on this host")
	gHiddenFlags = append(gHiddenFlags, "dmsg-server-ws-tls")
	skyenvStringVar(genConfigCmd.Flags(), &deploymentHost, "deployment", "${DEPLOYMENT}", "run a whole deployment in this visor and use it instead of prod. Takes the public host[:port] of its dmsg server (port 8080 by default), which runs on the visor key and becomes the transport port; the address resolver takes UDP port+13")
	skyenvStringVar(genConfigCmd.Flags(), &deploymentRedis, "deployment-redis", "${DEPLOYMENTREDIS}", "redis URL or socket path for the deployment; empty keeps its entries in memory")
	skyenvStringVar(genConfigCmd.Flags(), &deploymentWSSSuffix, "deployment-wss-suffix", "${DEPLOYMENTWSSSUFFIX}", "domain suffix of the deployment dmsg server's wss front, wss://<pk label>.<suffix>/dmsg, for browser visors")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgRelayAddr, "dmsg-relay-addr", "${DMSGRELAYADDR}", "loopback host:port for the dmsg relay acceptor, for local services that cannot use the unix socket (a different user than the visor). Requires --dmsg-relay-keys")
	skyenvStringVar(genConfigCmd.Flags(), &dmsgRelayKeys, "dmsg-relay-keys", "${DMSGRELAYKEYS}", "public keys allowed to attach to the dmsg relay, comma-separated. Required with --dmsg-relay-addr: a TCP listener has no filesystem gate")
	skyenvBoolVar(genConfigCmd.Flags(), &noDmsgRelay, "no-dmsg-relay", "${NODMSGRELAY:-false}", "do not serve the local dmsg relay acceptor at all (it is served by default)")
	gHiddenFlags = append(gHiddenFlags, "dmsg-server-public")

	genConfigCmd.Flags().BoolVar(&all, "all", false, "show all flags")

	//show all flags on help
	if os.Getenv("UNHIDEFLAGS") != "1" {
		for _, j := range gHiddenFlags {
			genConfigCmd.Flags().MarkHidden(j) //nolint:errcheck,gosec
		}
	}
	// --help skips PreRun, so refresh the defaults it shows here.
	genConfigCmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		skyenvfile = resolveSkyenvFile()
		refreshSkyenvDefaults(c.Flags())
		c.Parent().HelpFunc()(c, args)
	})
}

var genConfigCmd = &cobra.Command{
	Use:   "gen",
	Short: "Generate a config file",
	Long: func() string {
		if skyenv.OS == "linux" {
			if skyenvfile == "" {
				return `Generate a config file

	Config defaults file may also be specified with:
	SKYENV=/path/to/skywire.conf skywire-cli config gen
	print the SKYENV file template with:
	skywire-cli config gen -q`
			}
			if _, err := os.Stat(skyenvfile); err == nil {
				return `Generate a config file

	skyenv file detected: ` + skyenvfile
			}
			return `Generate a config file

	Config defaults file may also be specified with
	SKYENV=/path/to/skywire.conf skywire-cli config gen
	print the SKYENV file template with:
	skywire-cli config gen -q`
		}
		return `Generate a config file

	Custom deployment config (services-config.json) may be specified with:
	SKYDEPLOY=/path/to/services-config.json skywire cli config gen
	This overrides the embedded deployment defaults for all service URLs,
	DMSG servers, and DMSG endpoints. Use with --nofetch to skip HTTP fetch.`

	}(),
	PreRun: func(cmd *cobra.Command, _ []string) {
		log := logger
		// Every SKYENV-derived flag default was evaluated when this
		// package registered its flags, which can be long before the
		// env file is the one the caller means: on js/wasm `skywire
		// autoconfig` re-enters `config gen` in this same process,
		// after init. No flag names the env file, so here — before
		// anything reads a flag — is where its path is final.
		skyenvfile = resolveSkyenvFile()
		refreshSkyenvDefaults(cmd.Flags())
		genFlags = cmd.Flags()
		if envs || envfileOut != "" {
			envfile = envfileTemplate
			// Uncomment settings that match flags passed on the command line
			envfile = applyFlagsToConf(envfile, cmd)

			if envfileOut != "" {
				if err := os.WriteFile(envfileOut, []byte(envfile+"\n"), 0644); err != nil { //nolint:gosec
					log.Fatalf("Failed to write conf file: %v", err)
				}
				cmdutil.Printf("Conf template written to %s\n", envfileOut)
			} else {
				cmdutil.Println(envfile)
			}
			cmdutil.Exit(0)
		}

		//--all unhides flags, prints help menu, and exits
		if all {
			for _, j := range gHiddenFlags {
				f := cmd.Flags().Lookup(j)
				f.Hidden = false
			}
			cmd.Flags().MarkHidden("all") //nolint:errcheck,gosec
			internal.Catch(cmd.Flags(), cmd.Help())
			cmdutil.Exit(0)
		}
		// Re-resolve ${OUTPUT} before anything reads `output`.
		//
		// ${OUTPUT} is the advertised default of gen's -o, but it cannot
		// be trusted to still be in `output` by the time PreRun runs: the
		// variable is package-level and SHARED with `config update`,
		// whose own -o registration (PersistentFlags, default "") runs
		// later in the package's init order and overwrites whatever
		// gen's registration put there. The -o help text still shows the
		// skyenv value, so the clobber is invisible — which is why
		// `SKYENV=<file> cli config gen -r` appeared to ignore the env
		// file entirely: it wrote a cwd-relative skywire-config.json (or,
		// with -u/-p, the mode path) while the operator inspected the
		// OUTPUT file and found it untouched, with is_public false and no
		// hypervisors. Resolve it here, where the flag set knows whether
		// -o was actually passed on the command line.
		output = resolveGenOutput(cmd.Flags().Changed("out"), output, scriptExecString("${OUTPUT}"))

		//set default output filename
		if output == "" {
			outUnset = true
			confPath = skyenv.ConfigName
			output = confPath
		} else {
			confPath = output
		}

		if output == visorconfig.Stdout {
			stdout = true
			force = false
		}
		if stdout {
			regenerate = false
		}
		//--force will delete a config, which excludes --regen
		if (force) && (regenerate) {
			log.Fatal("Use of mutually exclusive flags: -f --force cannot override -r --regen")
		}
		// these flags overwrite each other
		if (usrEnv) && (pkgEnv) {
			log.Fatal("Use of mutually exclusive flags: -u --user and -p --pkg")
		}
		//enable local hypervisor by default for user
		if usrEnv && !cmd.Flags().Changed("ishv") {
			hypervisor = true
		}
		// Browser visor defaults: the resolving-proxy chain + the proxy
		// client ARE the page's clearnet path (the nested browser chains
		// dmsgweb :4445 → skynetweb :4446 → skysocks-client :1080 on the
		// virtual loopback), so they default ON under js — explicit flags
		// still win either way.
		if skyenv.OS == "js" {
			if !cmd.Flags().Changed("dmsgweb") {
				enableDmsgWeb = true
			}
			if !cmd.Flags().Changed("skynetweb") {
				enableSkynetWeb = true
			}
			if !cmd.Flags().Changed("startproxyclient") {
				enableProxyClientAutostart = true
			}
			// Route setup: a browser visor is not dmsg-reachable (no discovery
			// entry once it rides its host's relay), so the legacy path — the
			// setup node dialing the SOURCE back over dmsg to install its rules —
			// cannot work for it. The source-driven cascade installs the source's
			// rules locally and signs via the RSN over the source's own outbound
			// dmsg, so it is the default under js. --cascade=false still wins.
			if !cmd.Flags().Changed("cascade") {
				cascadeRouteSetup = true
			}
		}
		var err error
		if !stdout {
			if confPath, err = filepath.Abs(confPath); err != nil {
				log.WithError(err).Fatal("Invalid output provided.")
			}
			if force {
				if _, err := os.Stat(confPath); err == nil {
					err := os.Remove(confPath)
					if err != nil {
						log.WithError(err).Warn("Could not remove file")
					}
				} else {
					log.Info("Ignoring -f --force flag, config not found.")
				}
			}
		}
		// skywire-cli config gen -p
		if !stdout && outUnset {
			if pkgEnv {
				configName = skyenv.ConfigJSON
				confPath = visorconfig.SkywireConfig()
				output = confPath
			}
			if usrEnv {
				confPath = visorconfig.HomePath() + "/" + skyenv.ConfigName
				output = confPath
			}
		}
		if !regenerate && !stdout {
			//check if the config exists
			if _, err := os.Stat(confPath); err == nil {
				//error config exists !regen
				log.Fatal("Config file already exists. Specify the '-r --regen' flag to regenerate.")
			}
		}
		//don't write file with stdout
		if !stdout {
			if skyenv.OS == "linux" && !androidenv.Detected() {
				//warn when writing config as root to non root owned dir & fail on the reverse instance
				if statPath, err := androidenv.LookPath("stat"); err == nil {
					confPath1, _ := filepath.Split(confPath)
					if confPath1 == "" {
						confPath1 = "./"
					}
					owner, err := script.Exec(statPath + ` -c '%U' ` + confPath1).String()
					if err != nil {
						log.Error("cannot stat: " + confPath1)
					}
					rootOwner, err := script.Exec(statPath + ` -c '%U' /root`).String()
					if err != nil {
						log.Error("cannot stat: /root")
					}
					owner = strings.TrimSpace(owner)
					rootOwner = strings.TrimSpace(rootOwner)
					// The package case (-p, /opt/skywire owned by the
					// 'skywire' sysusers user) intentionally has root
					// writing into a non-root-owned directory — the
					// daemon either runs as root or `skywire autoconfig`
					// chowns the install to SKYWIRE_USER afterwards.
					// The old unconditional warn fired on every
					// `sudo skywire autoconfig`, masquerading
					// expected behavior as a problem. Suppress it for
					// the explicit -p case and add the actual path to
					// the message for the cases where it really is a
					// surprise (e.g. `sudo config gen` defaulting to
					// /home/$user/skywire-config.json).
					if (owner != rootOwner) && root && !pkgEnv {
						log.Warnf("writing config as root to %s (owned by %q, not root); pass -p for the package path or -o to choose explicitly", confPath, owner)
					}
					if !root && (owner == rootOwner) {
						log.Fatal("Insufficient permissions to write to the specified path")
					}
				}
			}
		}
		if pkgEnv && configServicePath == skyenv.SERVICESName {
			configServicePath = skyenv.SkywirePath + "/" + skyenv.SERVICESName
		}
	},
	Run: func(_ *cobra.Command, _ []string) {

		log := logger
		wasStdout := stdout
		var err error
		// enable errors from service conf fetch from the combination of these flags
		if stdout && hide {
			stdout = false
		}

		// A deployment visor serves its own services, so nothing is fetched.
		if deploymentHost == "" {
			fetchServiceConfig(log)
		}

		// reset the state of stdout
		stdout = wasStdout

		readExistingConfig(log)

		//generate the common config containing public & secret keys
		u := buildinfo.Version()
		x := u
		if u == "unknown" {
			//check for .git folder for versioning
			if _, err := os.Stat(".git"); err == nil {
				//attempt to version from git sources
				if gitPath, err := androidenv.LookPath("git"); err == nil {
					if x, err = script.Exec(gitPath + ` describe`).String(); err == nil {
						x = strings.ReplaceAll(x, "\n", "")
						x = strings.Split(x, "-")[0]
					}
				}
			}
		}
		pk, err := sk.PubKey()
		if err != nil {
			pk, sk = cipher.GenerateKeyPair()
		}

		conf.Common = new(visorconfig.Common)
		conf.Common.Version = x
		conf.Common.SK = sk
		conf.Common.PK = pk

		if deploymentHost != "" {
			if err := configureDeployment(pk); err != nil {
				log.WithError(err).Fatal("deployment")
			}
		}

		if services.DNSServer != "" {
			dnsServer = services.DNSServer
		}

		configureDMSGHTTP(log, err)

		configureServices(log)

		configureDMSG()

		configureTransports()

		configureRouting()

		configureLauncher(log)

		configureHypervisor(log)
		keepPersistentTransports()
		keepPtyKeyAccess()
		keepUserKeys()
		keepAutoconnect()
		if err := applyAutoconnectVars(); err != nil {
			log.Fatal(err)
		}
		keepTCPNotSentLowat()
		keepNetworkWatch()
		configureWSPeers(log)

		configureApps(log)

		configureResolvingProxies(log)

		applyOverrides()

		writeConfigOutput(log)
	},
}

// logIfNotStdout logs an error with a message only when output is not stdout.
func logIfNotStdout(log *logging.Logger, err error, msg string) {
	if !stdout {
		log.WithError(err).Error(msg)
	}
}

// fetchServiceConfig fetches service endpoints with the following priority:
//  1. DMSG — short-lived dmsghttp client using embedded servers (private, no DNS)
//  2. HTTP — plain HTTP to config service URL (current behavior)
//  3. Embedded — deployment.ServicesJSON (hardcoded defaults)
func fetchServiceConfig(log *logging.Logger) {
	var err error
	// A host held to its own dmsg servers must not reach the public ones here.
	if !noFetch && !dmsgHTTP && onlyDmsgServers == "" {
		// Try DMSG-first fetch if we have a config service DMSG address
		if fetchServiceConfigDmsg(log) {
			return
		}
		// Fall back to HTTP. A dmsg:// conf URL has no plain-HTTP form —
		// net/http rejects it with "unsupported protocol scheme" — so skip
		// straight to the embedded config rather than logging a bogus fetch
		// failure.
		if strings.HasPrefix(serviceConfURL, "dmsg://") {
			if !stdout {
				log.Warnf("Could not reach %s over dmsg; falling back on embedded config", serviceConfURL)
			}
			loadServicesFromFile(log)
			return
		}
		client := http.Client{Timeout: servicesFetchTimeout}
		if serviceConfURL == "" {
			serviceConfURL = "http://"
		}
		if !stdout {
			log.Infof("Fetching service endpoints from %s", serviceConfURL)
		}
		res, err := client.Get(serviceConfURL) //nolint:gosec
		if err != nil {
			logIfNotStdout(log, err, "Failed to fetch servers via HTTP")
			if !stdout {
				log.Warn("Falling back on embedded config")
			}
			loadServicesFromFile(log)
			return
		}
		defer res.Body.Close() //nolint:errcheck,gosec
		body, err := io.ReadAll(res.Body)
		if err != nil {
			log.WithError(err).Error("Failed to read HTTP response")
			loadServicesFromFile(log)
			return
		}
		if err := json.Unmarshal(body, &services); err != nil {
			logIfNotStdout(log, err, "Failed to unmarshal JSON response to services struct")
			if !stdout {
				log.Warn("Falling back on embedded config")
			}
			loadServicesFromFile(log)
			return
		}
		if !stdout {
			log.Infof("Fetched service endpoints from '%s'", serviceConfURL)
		}
		// Supplement missing DMSG fields from embedded config if the
		// config bootstrapper hasn't been updated to serve them yet.
		if !services.DmsgEndpointsSet() {
			embedded := deployment.Prod
			services.DmsgServers = embedded.DmsgServers
			services.ConfDmsg = embedded.ConfDmsg
			services.DmsgDiscoveryDmsg = embedded.DmsgDiscoveryDmsg
			services.TransportDiscoveryDmsg = embedded.TransportDiscoveryDmsg
			services.AddressResolverDmsg = embedded.AddressResolverDmsg
			services.RouteFinderDmsg = embedded.RouteFinderDmsg
			services.ServiceDiscoveryDmsg = embedded.ServiceDiscoveryDmsg
		}
	} else {
		body := deployment.ServicesJSON
		if configServicePath != "" {
			body, err = os.ReadFile(configServicePath) //nolint:gosec
			if err != nil {
				logIfNotStdout(log, err, "Failed to read config service from file")
				if !stdout {
					log.Warn("Falling back on embedded config")
				}
				return
			}
		}
		if err := json.Unmarshal(body, &servicesConfig); err != nil {
			logIfNotStdout(log, err, "Failed to unmarshal services-config.json file")
			if !stdout {
				log.Warn("Falling back on embedded config")
			}
			return
		}
		services = servicesConfig.Prod
	}
}

// fetchServiceConfigDmsg tries to fetch service config from the config-bootstrapper
// over DMSG using a short-lived direct client. Returns true if successful.
func fetchServiceConfigDmsg(log *logging.Logger) bool {
	embeddedConf := deployment.Prod

	// An explicit dmsg:// --url overrides the embedded conf-service address.
	// Without this the flag was silently ignored on the DMSG path and only
	// reached the (now dead for a dmsg-only deployment) plain-HTTP fallback.
	if strings.HasPrefix(serviceConfURL, "dmsg://") {
		embeddedConf.ConfDmsg = serviceConfURL
	}

	// Need both embedded DMSG servers and a config service DMSG address
	if len(embeddedConf.DmsgServers) == 0 || embeddedConf.ConfDmsg == "" {
		return false
	}

	if !stdout {
		log.Infof("Fetching service endpoints via DMSG from %s", embeddedConf.ConfDmsg)
	}

	// Bootstrap a short-lived DMSG client using embedded servers.
	// Use a discard logger in stdout mode to prevent DMSG client logs
	// from polluting the JSON output.
	ctx, cancel := context.WithTimeout(context.Background(), servicesFetchTimeout)
	defer cancel()

	// Generate ephemeral keypair for the fetch
	pk, sk := cipher.GenerateKeyPair()

	dmsgLog := log
	if stdout {
		silentLogger := logging.New()
		silentLogger.SetOutput(io.Discard)
		dmsgLog = &logging.Logger{FieldLogger: silentLogger}
	}

	dmsgBoot, err := dmsgboot.BootstrapDmsg(ctx, dmsgLog, pk, sk,
		dmsg.Prod.DmsgServers, embeddedConf.DmsgDiscovery, "", "")
	if err != nil {
		logIfNotStdout(log, err, "DMSG bootstrap failed for config fetch")
		return false
	}
	defer dmsgBoot.Close()

	// Pre-seed the conf service's PK in the dmsg client's entry cache.
	// The conf service runs as a direct client (it doesn't register in
	// the HTTP discovery), so dmsgC.DialStream's default disc lookup
	// fails with "entry is not found in discovery" — which is harmless
	// (the FallbackRoundTripper below recovers via plain HTTP) but
	// loud during a fresh apt install where every postinst log line
	// is operator-visible. Seeding the entry tells DialStream the conf
	// service is reachable via every embedded DMSG server as a
	// delegated relay, mirroring the visor-side
	// `seedDmsgServiceEntries` pattern in pkg/visor/init_dmsg.go.
	if confPK := dmsg.ExtractPKFromDmsgAddr(embeddedConf.ConfDmsg); confPK != "" {
		var pkObj cipher.PubKey
		if err := pkObj.UnmarshalText([]byte(confPK)); err == nil {
			serverPKs := make([]cipher.PubKey, 0, len(dmsg.Prod.DmsgServers))
			for i := range dmsg.Prod.DmsgServers {
				serverPKs = append(serverPKs, dmsg.Prod.DmsgServers[i].Static)
			}
			dmsgBoot.Client.SeedEntryCache(pkObj, &disc.Entry{
				Static: pkObj,
				Client: &disc.Client{DelegatedServers: serverPKs},
			})
		}
	}

	// Make HTTP request through DMSG transport using FallbackRoundTripper.
	// This tries each connected DMSG server directly, bypassing discovery
	// lookup (conf service uses a direct client, not registered in discovery).
	dmsgHTTPClient := &http.Client{
		Transport: dmsgclient.NewFallbackRoundTripper(ctx, []*dmsg.Client{dmsgBoot.Client}),
		Timeout:   servicesFetchTimeout,
	}

	res, err := dmsgHTTPClient.Get(embeddedConf.ConfDmsg)
	if err != nil {
		logIfNotStdout(log, err, "Failed to fetch config via DMSG")
		return false
	}
	defer res.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(res.Body)
	if err != nil {
		logIfNotStdout(log, err, "Failed to read DMSG response")
		return false
	}
	if err := json.Unmarshal(body, &services); err != nil {
		logIfNotStdout(log, err, "Failed to unmarshal DMSG config response")
		return false
	}
	if !stdout {
		log.Info("Fetched service endpoints via DMSG")
	}
	return true
}

// loadServicesFromFile reads service config from a file or embedded defaults.
func loadServicesFromFile(log *logging.Logger) {
	body := deployment.ServicesJSON
	if configServicePath != "" {
		var err error
		body, err = os.ReadFile(configServicePath)
		if err != nil {
			logIfNotStdout(log, err, "Failed to read config service from file")
			if !stdout {
				log.Warn("Falling back on hardcoded servers")
			}
			return
		}
	}
	if err := json.Unmarshal(body, &servicesConfig); err != nil {
		logIfNotStdout(log, err, "Failed to unmarshal services-config.json file")
		if !stdout {
			log.Warn("Falling back on hardcoded servers")
		}
		return
	}
	services = servicesConfig.Prod
}

// resolveGenOutput picks the path `config gen` writes. An -o passed on
// the command line always wins; otherwise ${OUTPUT} from the skyenv
// file, when that file set one; otherwise whatever the caller already
// had, which the mode (-p/-u) default resolves downstream.
func resolveGenOutput(changed bool, current, skyenvOutput string) string {
	if changed || skyenvOutput == "" {
		return current
	}
	return skyenvOutput
}

// skyenvKeyErr is why SK of the skyenv file could not be used, reported once gen runs.
var skyenvKeyErr error

// readExistingConfig reads an old config file when regenerating, preserving
// the secret key and optionally hypervisor/dmsgpty whitelist keys.
func readExistingConfig(log *logging.Logger) {
	if skyenvKeyErr != nil && !genFlags.Changed("sk") {
		log.WithError(skyenvKeyErr).Fatal("SK in the skyenv file is not a valid secret key")
	}
	var oldConf visorconfig.V1
	if regenerate {
		// Read the JSON configuration file
		oldConfJSON, err := os.ReadFile(confPath)
		if err != nil {
			if !stdout || stdout && hide {
				if !errors.Is(err, fs.ErrNotExist) {
					// Going on would replace the visor's key with a new one.
					log.Fatalf("Failed to read config file: %v", err)
				}
				log.Errorf("Failed to read config file: %v", err)
			}
		} else {
			// Decode JSON data
			err = json.Unmarshal(oldConfJSON, &oldConf)
			if err != nil {
				if !stdout || stdout && hide {
					log.WithError(err).Fatal("Failed to unmarshal old config json")
				}
				_, sk = cipher.GenerateKeyPair()
			} else {
				// An explicitly supplied key wins over the one already in the
				// config: --sk, or SK in skywire.conf, which the flag default
				// reads. Taking oldConf.SK unconditionally made SK look like it
				// pinned the visor's identity while silently doing nothing,
				// because autoconfig regenerates on every run and handed the old
				// key straight back. Unset leaves sk null, so the overwhelmingly
				// common case still keeps the existing identity.
				if sk.Null() {
					sk = oldConf.SK
				}
				if retainHypervisors {
					for _, j := range oldConf.Hypervisors {
						hypervisorPKs = hypervisorPKs + "," + fmt.Sprintf("\t%s\n", j)
					}
					for _, j := range oldConf.Pty.Whitelist {
						dmsgptyWlPKs = dmsgptyWlPKs + "," + fmt.Sprintf("\t%s\n", j)
					}
				}
			}
		}
	}
	// Store oldConf for later use in configureRouting and configureDMSG
	oldConfCache = &oldConf
}

// oldConfCache holds the previously-read config for use across configure* functions.
var oldConfCache *visorconfig.V1

// genFlags is gen's flag set once it runs, for Changed checks outside the command.
var genFlags *pflag.FlagSet

// externalSkysocksArgs adds "serve" to the args of an older config, which has
// "app skysocks". That is a group of commands now and starts nothing.
func externalSkysocksArgs(args []string) []string {
	if len(args) < 2 || args[0] != "app" || args[1] != skyenv.SkysocksName || (len(args) > 2 && args[2] == "serve") {
		return args
	}
	return slices.Concat(args[:2], []string{"serve"}, args[2:])
}

// daemonFlagsRename replaces a flag that the skycoin daemon no longer knows and would refuse
// to start with.
func daemonFlagsRename(args []string) []string {
	out := slices.Clone(args)
	for i, a := range out {
		if rest, ok := strings.CutPrefix(a, "--enable-gui-api-sets"); ok && (rest == "" || rest[0] == '=') {
			out[i] = "--enable-api-sets" + rest
		}
	}
	return out
}

// appArgsForCommand puts the command words that built starts with, such as "app skychat", in
// front of kept args. They differ between an app inside the visor and an external one.
func appArgsForCommand(kept, built []string) []string {
	return slices.Concat(appCommandWords(built), kept[len(appCommandWords(kept)):])
}

// keepUnflaggedSettings carries over the settings of an old config that config gen has no
// flag for, or autoconfig would drop them at the next update.
func keepUnflaggedSettings(old *visorconfig.V1) {
	conf.HypervisorRPCRestricted = conf.HypervisorRPCRestricted || old.HypervisorRPCRestricted
	conf.Skymail = cmp.Or(conf.Skymail, old.Skymail)
	conf.DmsgAsync = cmp.Or(conf.DmsgAsync, old.DmsgAsync)
	conf.Skychat = cmp.Or(conf.Skychat, old.Skychat)
	conf.SurveyClientSK = cmp.Or(conf.SurveyClientSK, old.SurveyClientSK)
	conf.GCTraceSamples = cmp.Or(conf.GCTraceSamples, old.GCTraceSamples)
	if conf.LogServer != nil && old.LogServer != nil {
		conf.LogServer.LocalDisabled = conf.LogServer.LocalDisabled || old.LogServer.LocalDisabled
	}
	if conf.STCP != nil && old.STCP != nil && len(conf.STCP.PKTable) == 0 {
		conf.STCP.PKTable = old.STCP.PKTable
	}
	if old.Dmsgscp != nil && len(old.Dmsgscp.Whitelist) > 0 {
		if conf.Dmsgscp == nil {
			conf.Dmsgscp = &visorconfig.Dmsgscp{}
		}
		conf.Dmsgscp.Whitelist = old.Dmsgscp.Whitelist
	}
	if old.Stats != nil {
		stats := *old.Stats
		stats.Disabled, stats.RetentionDays = false, 0
		if conf.Stats != nil {
			stats.Disabled, stats.RetentionDays = conf.Stats.Disabled, conf.Stats.RetentionDays
		}
		if stats != (visorconfig.Stats{}) {
			conf.Stats = &stats
		}
	}
	for i := range conf.CoinNodes {
		for _, node := range old.CoinNodes {
			if node.LocalAddr == conf.CoinNodes[i].LocalAddr && len(conf.CoinNodes[i].Whitelist) == 0 {
				conf.CoinNodes[i].Whitelist = node.Whitelist
			}
		}
	}
}

// keepLANDmsgServer keeps the key and the hand-set fields of the LAN dmsg server of an old
// config, since visors that know it dial it by that key.
func keepLANDmsgServer(built *visorconfig.LANDmsgServerConf) *visorconfig.LANDmsgServerConf {
	if !regenerate || oldConfCache == nil || oldConfCache.Hypervisor == nil {
		return built
	}
	old := oldConfCache.Hypervisor.LANDmsgServer
	if old == nil || old.SK.Null() {
		return built
	}
	kept := *old
	kept.Port, kept.PublicAddress = built.Port, built.PublicAddress
	pk, err := kept.SK.PubKey()
	if err != nil {
		return built
	}
	kept.PK = pk
	return &kept
}

// mergeExistingApps makes a regenerate non-destructive to the launcher apps.
// Without it, `config gen -r` rebuilds the apps list from the current defaults,
// which both adds newly-introduced apps AND silently drops any app the operator
// added by hand (plus resetting their per-app toggles). This reconciles the
// freshly-built default list against the previous config so that:
//
//   - operator-toggled fields on apps present in both (AutoStart, Args,
//     LauncherMode, RestartPolicy) are restored from the old entry — so a regen
//     doesn't reset e.g. a skysocks-client's --srv or an app you enabled
//     (an autostart set in skywire.conf or by flag still wins, #6184);
//   - custom apps present only in the old config are carried over verbatim; and
//   - brand-new default apps (added since the old config was written) still
//     appear.
//
// Structural/versioned fields (Binary, Port) always come from the freshly-built
// defaults. No-op when not regenerating or when the old config had no apps.
func mergeExistingApps(log *logging.Logger) {
	if !regenerate || oldConfCache == nil {
		return
	}
	// app_settings is written by the VISOR, not by config gen: it is where
	// `skywire cli proxy settings k=v` persists the live app knobs so they
	// survive a restart. Nothing on the gen side can reconstruct it, so a
	// regen that rebuilds the config from defaults silently resets every
	// knob the operator set. Carry it over.
	if len(oldConfCache.AppSettings) > 0 {
		conf.AppSettings = oldConfCache.AppSettings
	}
	// embedded_services is the operator's too: the deployment services a host
	// visor runs. A regen without it would drop them at the next update.
	if len(oldConfCache.EmbeddedServices) > 0 && len(conf.EmbeddedServices) == 0 {
		conf.EmbeddedServices = oldConfCache.EmbeddedServices
	}
	// So is an explicit memory_limit. "auto" was only the old generated default,
	// so a regen replaces it with the "none" default.
	if l := oldConfCache.MemoryLimit; l != "" && l != "auto" && memoryLimit == "" {
		conf.MemoryLimit = oldConfCache.MemoryLimit
	}
	// So is where the status page of those services is served.
	if oldConfCache.DeploymentStatusAddr != "" {
		conf.DeploymentStatusAddr = oldConfCache.DeploymentStatusAddr
	}
	// keyring is the visor's too: the keys it minted for labels and the next
	// index. Dropping it re-issues an index already in use.
	if oldConfCache.KeyRing != nil {
		conf.KeyRing = oldConfCache.KeyRing
	}
	// rewards hosts a reward system UI on this visor. config gen has no flag for
	// it, so a regen keeps it as it was.
	if oldConfCache.Rewards != nil {
		conf.Rewards = oldConfCache.Rewards
	}
	// host_bridge is written by the visor, when it connects to a host bridge.
	if oldConfCache.HostBridge != nil {
		conf.HostBridge = oldConfCache.HostBridge
	}
	keepUnflaggedSettings(oldConfCache)
	if oldConfCache.Launcher == nil {
		return
	}
	old := oldConfCache.Launcher.Apps
	if len(old) == 0 {
		return
	}
	oldByName := make(map[string]appserver.AppConfig, len(old))
	for _, a := range old {
		oldByName[a.Name] = a
	}
	declared := declaredAutostarts()
	newByName := make(map[string]struct{}, len(conf.Launcher.Apps))
	var added []string
	for i := range conf.Launcher.Apps {
		name := conf.Launcher.Apps[i].Name
		newByName[name] = struct{}{}
		prev, ok := oldByName[name]
		if !ok {
			added = append(added, name)
			continue
		}
		conf.Launcher.Apps[i].AutoStart = prev.AutoStart
		if len(prev.Args) > 0 {
			built := conf.Launcher.Apps[i].Args
			kept := appArgsForCommand(externalSkysocksArgs(prev.Args), built)
			// A value set in skywire.conf wins over the kept args, or it could never
			// reach a config that already has them.
			if name == skyenv.SkycoinWebName && skycoinWebElectrum != "" {
				kept = setFlag(kept, "--btc-electrum-url", skycoinWebElectrum)
			}
			if name == skyenv.SkychatName && skychatAddr != skyenv.SkychatAddr {
				kept = setFlag(kept, "--addr", skychatAddr)
			}
			if name == skyenv.SkycoinDaemonName || strings.HasPrefix(name, skyenv.SkycoinDaemonName+"-") {
				kept = daemonFlagsRename(kept)
			}
			conf.Launcher.Apps[i].Args = declaredAppArgs(name, kept, built)
		}
		// The same for skydns: its CA and autostart come from skywire.conf when set.
		if name == skyenv.SkyDNSName {
			if skyDNSEnable {
				conf.Launcher.Apps[i].AutoStart = true
			}
			if resolverCA != "" {
				conf.Launcher.Apps[i].Args = setFlag(conf.Launcher.Apps[i].Args, "--ca", resolverCA)
			}
		}
		if on, ok := declared[name]; ok {
			conf.Launcher.Apps[i].AutoStart = on
		}
		// Env belongs with the args it was written for: an old skycoin-web entry
		// reaches its .dmsg node through HTTP_PROXY, which its args do not carry.
		if len(prev.Env) > 0 {
			conf.Launcher.Apps[i].Env = prev.Env
		}
		if prev.LauncherMode != "" {
			conf.Launcher.Apps[i].LauncherMode = prev.LauncherMode
		}
		if prev.RestartPolicy != "" {
			conf.Launcher.Apps[i].RestartPolicy = prev.RestartPolicy
		}
	}
	var carried []string
	for _, a := range old {
		if _, ok := newByName[a.Name]; !ok {
			conf.Launcher.Apps = append(conf.Launcher.Apps, a)
			carried = append(carried, a.Name)
		}
	}
	if len(added) > 0 {
		log.Infof("regen: added %d new default app(s): %s", len(added), strings.Join(added, ", "))
	}
	if len(carried) > 0 {
		log.Infof("regen: preserved %d custom app(s): %s", len(carried), strings.Join(carried, ", "))
	}
}

// genValueDeclared reports whether the flag is on the command line or its variable
// in skywire.conf. A declared value wins over the old config.
func genValueDeclared(flag, key string) bool {
	return (genFlags != nil && genFlags.Changed(flag)) || scriptExecString("${"+key+"}") != ""
}

// declaredAutostarts returns the autostart of each app whose toggle is set on
// the command line or in skywire.conf. A regen keeps the old autostart for the rest.
func declaredAutostarts() map[string]bool {
	toggles := []struct {
		app, flag, key string
		on             bool
	}{
		{skyenv.SkychatName, "servechat", "SKYCHAT", skychatEnable},
		{skyenv.SkysocksName, "serveproxy", "PROXYSERVER", proxyServerEnable},
		{skyenv.VPNServerName, "servevpn", "VPNSERVER", vpnServerEnable},
		{skyenv.VPNRouterName, "servevpnrouter", "VPNROUTER", vpnRouterEnable},
		{skyenv.SkyDNSName, "skydns", "SKYDNS", skyDNSEnable},
		{skyenv.SkycoinWebName, "skycoinweb", "SKYCOINWEB", skycoinWebEnable},
		{skyenv.SkycoinDaemonName, "skycoind", "SKYCOIND", skycoinDaemonEnable},
	}
	out := make(map[string]bool, len(toggles))
	for _, t := range toggles {
		if genValueDeclared(t.flag, t.key) {
			out[t.app] = t.on
		}
	}
	return out
}

// noServerAppsOn turns off vpn-server and skysocks autostart on js. A browser
// tab can neither forward IP nor dial raw TCP, so either server there only
// errors or accepts clients it cannot serve. It runs after mergeExistingApps
// because a regen would otherwise restore the old config's autostart.
func noServerAppsOn(goos string, apps []appserver.AppConfig) {
	if goos != "js" {
		return
	}
	for i := range apps {
		if apps[i].Name == skyenv.VPNServerName || apps[i].Name == skyenv.SkysocksName {
			apps[i].AutoStart = false
		}
	}
}

// configureDMSGHTTP loads dmsghttp server list when dmsg URLs are needed.
// Deployment services are dmsg-only; the DMSG fields are already in the services
// struct from services-config.json. The separate dmsghttp-config.json path is
// retained for backward compatibility and custom deployment overrides.
func configureDMSGHTTP(log *logging.Logger, outerErr error) {
	_ = outerErr
	{
		if dmsgHTTPPath != "" {
			// Override: load from user-supplied dmsghttp-config.json
			dmsghttpConfigData, err := os.ReadFile(dmsgHTTPPath)
			if err != nil {
				log.Fatalf("Failed to read config file: %v", err)
			}
			err = json.Unmarshal(dmsghttpConfigData, &dmsgHTTPServersList)
			if err != nil {
				log.WithError(err).Fatal("Failed to unmarshal " + skyenv.DMSGHTTPName)
			}
		} else if !services.DmsgEndpointsSet() {
			// Fallback: if fetched config didn't have DMSG fields,
			// try parsing the embedded config for legacy DmsgHTTPServers format
			err := json.Unmarshal(deployment.ServicesJSON, &dmsgHTTPServersList)
			if err != nil {
				log.WithError(err).Warn("Failed to parse legacy dmsghttp config from embedded services")
			}
		}
		// else: services struct already has DMSG fields from unified config
	}
}

// configureServices validates and merges service endpoints from flags and
// fetched data (survey whitelist, route setup nodes, transport setup PKs).
func configureServices(log *logging.Logger) {
	//fall back on  defaults
	var routeSetupPKs cipher.PubKeys
	var tpSetupPKs cipher.PubKeys
	var surveyWlPKs cipher.PubKeys
	// If nothing was fetched
	if services.SurveyWhitelist == nil {
		// By default
		log.Error("Services were not fetched from default conf service URL")

	}
	//if the flag is not empty
	if surveyWhitelistPKs != "" {
		// validate public keys set via flag / fail explicitly on errors
		if err := surveyWlPKs.Set(surveyWhitelistPKs); err != nil {
			log.Fatalf("bad key set for survey whitelist flag: %v", err)
		}
	}
	services.SurveyWhitelist = append(services.SurveyWhitelist, surveyWlPKs...)

	if services.DmsgDiscovery == "" && services.DmsgDiscoveryDmsg == "" {
		log.Fatalf("Dmsg Discovery not set (neither HTTP nor DMSG)")
	}
	if services.TransportDiscovery == "" && services.TransportDiscoveryDmsg == "" {
		log.Fatalf("Transport Discovery not set (neither HTTP nor DMSG)")
	}
	if routeSetupNodes != "" {
		if err := routeSetupPKs.Set(routeSetupNodes); err != nil {
			log.Fatalf("bad key set for route setup node flag: %v", err)
		}
	}
	services.RouteSetupNodes = append(services.RouteSetupNodes, routeSetupPKs...)
	if services.RouteSetupNodes == nil {
		log.Fatalf("Route Setup node not set")
	}
	if transportSetupPKs != "" {
		if err := tpSetupPKs.Set(transportSetupPKs); err != nil {
			log.Fatalf("bad key set for transport setup node flag: %v", err)
		}
	}
	services.TransportSetupPKs = append(services.TransportSetupPKs, tpSetupPKs...)
	if services.TransportSetupPKs == nil {
		log.Fatalf("Route Setup node not set")
	}
}

// serviceProjectionJQ returns the JQ filter to project the generated
// visor config into a service-specific config shape. Returns empty
// string when no projection flag is set, so writeConfigOutput emits
// the regular visor config. The projections deliberately mirror the
// existing fields the target service already accepts — they don't
// invent new schema, only rearrange the visor config's keys.
//
// Mutually-exclusive flags: only the FIRST set flag wins, in
// precedence order sn → dmsgsrv → disc. The CLI rejects multiple
// flags upstream of this helper, but the precedence here keeps
// behavior deterministic if that check is ever bypassed.
func serviceProjectionJQ() string {
	switch {
	case snConfig:
		return "{public_key: .pk, secret_key: .sk, dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}, transport_discovery: (.transport.discovery_dmsg // .transport.discovery), log_level: .log_level}"
	case dmsgSrvConfig:
		// Project to a dmsg-server config. The output `dmsg` block
		// mirrors the visor's `dmsg` block shape — same fields,
		// `discovery` / `discovery_dmsg` / `servers` / `sessions_count`
		// carried straight over. Single-deployment shape (object form)
		// by default; users with multi-deployment requirements hand-
		// edit the `dmsg` field into an array of the same per-element
		// shape. `public_address` lives at the top level (one external
		// address for the single TCP listener); the per-deployment
		// override `advertised_address` inside `dmsg[i]` is only set
		// when the multi-network NAT case requires it.
		return "{public_key: .pk, secret_key: .sk, dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}, public_address: \"\", local_address: \":8081\", health_endpoint_address: \":8082\", log_level: .log_level, max_sessions: 2048}"
	case dmsgDiscConfig:
		// Project to a dmsg-discovery config. Keys map onto the
		// Config struct in cmd/dmsg/dmsg-discovery/commands/config.go.
		// dmsg_servers is the static transit set (replaces the
		// runtime read of deployment.Prod.DmsgServers).
		return "{public_key: .pk, secret_key: .sk, addr: \":9090\", redis: \"redis://localhost:6379\", dmsg_port: 80, mode: \"dual\", dmsg_servers: .dmsg.servers, log_level: .log_level}"
	case tpdConfig:
		// Project to a transport-discovery config. The `dmsg` block
		// matches the shape used by every other service in this
		// family so operators see one schema everywhere.
		return "{public_key: .pk, secret_key: .sk, addr: \":9091\", redis: \"redis://localhost:6379\", redis_pool_size: 10, entry_timeout: 300000000000, log_level: .log_level, tag: \"transport_discovery\", mode: \"dual\", store_data_path: \"/var/lib/skywire/tpd/bandwidth\", uptime_db: \"/var/lib/skywire/tpd/uptime.db\", dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}}"
	case sdConfig:
		// Project to a service-discovery config. Same `dmsg` shape.
		return "{public_key: .pk, secret_key: .sk, addr: \":9098\", redis: \"redis://localhost:6379\", entry_timeout: 300000000000, log_level: .log_level, mode: \"dual\", dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}}"
	case arConfig:
		// Project to an address-resolver config.
		return "{public_key: .pk, secret_key: .sk, addr: \":9093\", udp_addr: \":30178\", redis: \"redis://localhost:6379\", redis_pool_size: 10, entry_timeout: 300000000000, log_level: .log_level, tag: \"address_resolver\", mode: \"dual\", dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}}"
	case rfConfig:
		// Project to a route-finder config.
		return "{public_key: .pk, secret_key: .sk, addr: \":9092\", redis: \"redis://localhost:6379\", redis_pool_size: 10, log_level: .log_level, tag: \"route_finder\", mode: \"dual\", dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}}"
	}
	return ""
}

// configureDMSG sets up the DMSG configuration on conf, preserving protocol
// from a previous config if regenerating.

func configureDMSG() {
	conf.Dmsg = &dmsgc.DmsgConfig{
		Discovery:            services.DmsgDiscovery,
		SessionsCount:        minDmsgSess,
		Servers:              []*disc.Entry{},
		ConnectedServersType: "all",
		Protocol:             "yamux",
		Carriers:             skyenv.DefaultDmsgCarriers,
	}
	if oldConfCache != nil && oldConfCache.Dmsg != nil {
		if oldConfCache.Dmsg.Protocol != "" {
			conf.Dmsg.Protocol = oldConfCache.Dmsg.Protocol
		}
		if len(oldConfCache.Dmsg.Carriers) > 0 {
			conf.Dmsg.Carriers = oldConfCache.Dmsg.Carriers
		}
	}
}

// configureTransports sets up transport configuration on conf.
func configureTransports() {
	tpLogPath := skyenv.LocalPath + "/" + skyenv.TpLogStore
	hypervisorAutoconnect := skyenv.HypervisorAutoconnect
	dmsgServerTransports := !noDmsgServerTransports
	conf.Transport = &visorconfig.Transport{
		Discovery:             services.TransportDiscovery, //utilenv.TpDiscAddr,
		AddressResolver:       services.AddressResolver,    //utilenv.AddressResolverAddr,
		PublicAutoconnect:     skyenv.PublicAutoconnect,
		HypervisorAutoconnect: &hypervisorAutoconnect,
		DmsgServerTransports:  &dmsgServerTransports,
		TransportSetupPKs:     services.TransportSetupPKs,
		LogStore: &visorconfig.LogStore{
			// "file" (the retired on-disk CSV store) is now a no-op that only warns
			// at boot; default fresh configs to "memory" so they don't carry it.
			Type:             visorconfig.MemoryLogStore,
			Location:         tpLogPath,
			RotationInterval: visorconfig.DefaultLogRotationInterval,
		},
		SudphPort:          sudphPort,
		StcprPort:          stcprPort,
		TransportPort:      transportPort,
		ARTransportLimit:   arTransportLimit,
		NoDirectTransports: noDirectTransports,
	}
}

// minHopsValue returns the --min-hops flag value clamped to a valid uint16.
// Negative input (nonsensical for a hop count) is treated as 0 (no minimum).
func minHopsValue() uint16 {
	if genMinHops < 0 {
		return 0
	}
	return uint16(genMinHops) //nolint:gosec
}

// configureRouting sets up routing configuration on conf, preserving MinHops
// from a previous config if regenerating.
func configureRouting() {
	conf.Routing = &visorconfig.Routing{
		RouteFinder:        services.RouteFinder,     //utilenv.RouteFinderAddr,
		RouteSetupNodes:    services.RouteSetupNodes, //[]cipher.PubKey{utilenv.MustPK(utilenv.SetupPK)},
		RouteFinderTimeout: visorconfig.DefaultTimeout,
		MinHops:            minHopsValue(),
		CalculateRoutes:    enableCalculateRoutes,
		MuxFEC:             enableMuxFEC,
		// Default routing policy: "none" (a single route, no mux). The adaptive
		// composite preset is still maturing — it is not yet reliable under load —
		// so it is NOT the shipped default. Operators opt in explicitly by setting
		// POLICYPERDIAL in /etc/skywire.conf (or --policy, or a per-app launcher
		// routing_policy); an explicit skywire.conf value is always honored and
		// wins over this default (see the resolve logic below).
		PolicyPerDial: "none",
		// Cascade route setup is opt-in (--cascade) on native builds until enough
		// of the network runs the cascade handler (#3843 gates 1/3/4 passed; the
		// former "multihop data-plane bug" was #3085). Default ON under js: see the
		// browser-defaults block above.
		EnableCascadeRouteSetup: cascadeRouteSetup,
	}

	if policyPerDial != "" {
		conf.Routing.PolicyPerDial = policyPerDial
	} else {
		// No explicit policy set in /etc/skywire.conf (POLICYPERDIAL) or via
		// --policy: default to "none" (a single route, no mux). The adaptive
		// preset is still maturing under load, so it is opt-in until it's solid.
		conf.Routing.PolicyPerDial = "none"
	}

	if oldConfCache != nil && oldConfCache.Routing != nil {
		// Keep the old min_hops unless --min-hops or MINHOPS sets one. An old 0 is a
		// former default that would turn routing off.
		if oldConfCache.Routing.MinHops != 0 && !genValueDeclared("min-hops", "MINHOPS") {
			conf.Routing.MinHops = oldConfCache.Routing.MinHops
		}
		// Keep an opted-in cascade unless --cascade or CASCADE says otherwise.
		if oldConfCache.Routing.EnableCascadeRouteSetup && !genValueDeclared("cascade", "CASCADE") {
			conf.Routing.EnableCascadeRouteSetup = true
		}
		// routing.router_settings / router_app_settings are the visor's
		// own persistence for `skywire cli route settings k=v` — the
		// knob catalog that replaced the 17 router constants. config gen
		// has no flag for any of them and cannot regenerate them, so a
		// regen that dropped the maps would reset a live sweep to the
		// binary's compiled-in defaults on the next restart. Same
		// contract as launcher.app_settings in mergeExistingApps.
		// Explicitly regen-gated (unlike MinHops above, which is reached
		// only on a regen anyway): these maps are visor-written state, so
		// a fresh generate must never inherit them.
		if regenerate && len(oldConfCache.Routing.RouterSettings) > 0 {
			conf.Routing.RouterSettings = oldConfCache.Routing.RouterSettings
		}
		if regenerate && len(oldConfCache.Routing.RouterAppSettings) > 0 {
			conf.Routing.RouterAppSettings = oldConfCache.Routing.RouterAppSettings
		}
		// routing.transport_preference is the third of the same kind: the
		// visor writes it from `cli tp preference`, config gen has no flag
		// for it, and a regen was silently reverting the order.
		if regenerate && len(oldConfCache.Routing.TransportPreference) > 0 {
			conf.Routing.TransportPreference = oldConfCache.Routing.TransportPreference
		}
		// Per-dial routing policy is deliberately NOT preserved from the old JSON
		// across regen: /etc/skywire.conf (POLICYPERDIAL), surfaced above as
		// policyPerDial, is the single source of truth. An explicit skywire.conf
		// value is honored (handled above); otherwise regen adopts the current
		// default ("none"), so a config that only ever carried the previous
		// adaptive default flips to none instead of pinning a stale default. A
		// deliberate choice must live in POLICYPERDIAL (or be re-applied to the
		// JSON after each regen).
	}
}

// configureLauncher sets up the app launcher, dmsgpty, STCP, UI server,
// log server, and other base config fields. It also applies dmsghttp
// overrides if enabled.
func configureLauncher(log *logging.Logger) {
	_ = log
	localPath := skyenv.LocalPath
	conf.Launcher = &visorconfig.Launcher{
		ServiceDisc:   services.ServiceDiscovery, //utilenv.ServiceDiscAddr,
		Apps:          nil,
		ServerAddr:    skyenv.AppSrvAddr,
		BinPath:       skyenv.AppBinPath,
		DisplayNodeIP: displayNodeIP,
	}
	if cliAddr != "" {
		conf.CLIAddr = cliAddr
	} else {
		conf.CLIAddr = skyenv.RPCAddr
	}
	conf.LogLevel = logLevel
	conf.LocalPath = localPath
	conf.FlightRecorder = enableFlightRecorder
	conf.Skyenv = skyenvSource()
	if stunServers != "" {
		conf.StunServers = strings.Split(stunServers, ",")
		for i := range conf.StunServers {
			conf.StunServers[i] = strings.TrimSpace(conf.StunServers[i])
		}
	} else {
		conf.StunServers = services.StunServers //utilenv.GetStunServers()
	}
	if shutdownTimeout != "" {
		d, err := time.ParseDuration(shutdownTimeout)
		if err != nil {
			log.WithError(err).Fatal("Failed to parse shutdown timeout")
		}
		conf.ShutdownTimeout = visorconfig.Duration(d)
	} else {
		conf.ShutdownTimeout = visorconfig.DefaultTimeout
	}
	conf.GeoIP = services.GeoIP
	if conf.GeoIP == "" {
		conf.GeoIP = deployment.Prod.GeoIP
	}
	// Written out so the setting is visible. "none" sets no Go memory limit.
	conf.MemoryLimit = "none"
	if memoryLimit != "" {
		if err := checkMemoryLimit(memoryLimit); err != nil {
			log.Fatal(err)
		}
		conf.MemoryLimit = memoryLimit
	}
	// Config bootstrap service
	conf.ConfService = serviceConfURL
	conf.ConfServiceDmsg = services.ConfDmsg
	if conf.ConfServiceDmsg == "" {
		conf.ConfServiceDmsg = deployment.Prod.ConfDmsg
	}
	// Reward system endpoints
	conf.RewardSystem = services.RewardSystem
	conf.RewardSystemDmsg = services.RewardSystemDmsg
	if conf.RewardSystem == "" {
		conf.RewardSystem = deployment.Prod.RewardSystem
	}
	if conf.RewardSystemDmsg == "" {
		conf.RewardSystemDmsg = deployment.Prod.RewardSystemDmsg
	}
	if rewardSkyAddr != "" {
		canonical, xpub, err := rewardconfig.ValidateRewardAddress(rewardSkyAddr)
		if err != nil {
			log.WithError(err).Fatal("Invalid reward address")
		}
		// An existing REWARDSKYADDR still applies, so a regen never drops an
		// operator's address, but a new one should be an xpub.
		if !xpub {
			log.Warn(rewardconfig.SingleAddressRisk)
		}
		conf.RewardAddress = canonical
	}
	if alertEmail != "" {
		conf.Alerts = &alerts.Settings{}
		for _, a := range strings.Split(alertEmail, ",") {
			if a = strings.TrimSpace(a); a != "" {
				conf.Alerts.EmailTo = append(conf.Alerts.EmailTo, a)
			}
		}
		if err := conf.Alerts.Validate(); err != nil {
			log.WithError(err).Fatal("Invalid alert email")
		}
	}

	dmsgptyAddr := pty.DefaultCLIAddr()
	conf.Pty = &visorconfig.Pty{
		DmsgPort:           skyenv.DmsgPtyPort,
		CLINet:             skyenv.DmsgPtyCLINet,
		CLIAddr:            dmsgptyAddr,
		SshListen:          ptySSHListen,
		PersistentSessions: ptyPersist,
		AllowRPCExec:       ptyRPCExec,
	}

	conf.STCP = &network.STCPConfig{
		ListeningAddress: skyenv.STCPAddr,
		PKTable:          nil,
	}

	// Log Server configuration (localhost serving disabled by default)
	// Set local_addr to e.g. "localhost:8002" to enable localhost serving without auth
	conf.LogServer = &visorconfig.LogServer{
		LocalAddr: logServerAddr,
	}
	conf.LogHookLevel = logHookLevel
	if noDmsgscp || dmsgscpRoot != "" {
		conf.Dmsgscp = &visorconfig.Dmsgscp{Disabled: noDmsgscp, RootDir: dmsgscpRoot}
	}
	if noStats || statsRetention != 0 {
		conf.Stats = &visorconfig.Stats{Disabled: noStats, RetentionDays: statsRetention}
	}

	// Configure service URLs based on connection mode:
	// --dmsghttp: DMSG-only (overwrite HTTP URLs with DMSG URLs)
	// --http: HTTP-only (no DMSG fields, default HTTP URLs kept)
	// Service-URL mode: dmsg-only by DEFAULT (dmsg:// URLs in the primary
	// fields, no http). --dual keeps the http URLs with dmsg in the _dmsg
	// fallback fields. --http (isHTTPOnly) skips the dmsg fields entirely.
	// --dmsghttp forces dmsg-only (== the default) for backward compatibility.
	// Deployment services are dmsg-only: the dmsg:// service URLs go straight into
	// the primary config fields. (Plain-HTTP to deployment services is no longer
	// supported — the former --http / --dual modes are gone.) The dmsg URLs come
	// from services-config.json's *_dmsg fields, the single source of truth.
	if services.DmsgEndpointsSet() {
		conf.Dmsg.Servers = deployment.DmsgServerEntriesToDisc(services.DmsgServers)
		conf.Dmsg.Discovery = services.DmsgDiscoveryDmsg
		conf.Transport.AddressResolver = services.AddressResolverDmsg
		conf.Transport.Discovery = services.TransportDiscoveryDmsg
		conf.Routing.RouteFinder = services.RouteFinderDmsg
		conf.Launcher.ServiceDisc = services.ServiceDiscoveryDmsg
	} else if dmsgHTTPServersList != nil {
		// Legacy fallback: separate dmsghttp-config.json (custom deployments).
		dmsgConf := &dmsgHTTPServersList.Prod
		conf.Dmsg.Servers = dmsgConf.DMSGServers
		conf.Dmsg.Discovery = dmsgConf.DMSGDiscovery
		conf.Transport.AddressResolver = dmsgConf.AddressResolver
		conf.Transport.Discovery = dmsgConf.TransportDiscovery
		conf.Routing.RouteFinder = dmsgConf.RouteFinder
		conf.Launcher.ServiceDisc = dmsgConf.ServiceDiscovery
	}

	// DMSGSERVERS replaces the deployment's servers and is the whole list.
	if onlyDmsgServers != "" {
		conf.Dmsg.Servers, conf.Dmsg.ServersOnly = nil, true
		for s := range strings.SplitSeq(onlyDmsgServers, ",") {
			entry, err := dmsgclient.ParseServerAddr(strings.TrimSpace(s))
			if err != nil {
				log.WithError(err).Fatal("--dmsg-servers")
			}
			conf.Dmsg.Servers = append(conf.Dmsg.Servers, entry)
		}
	}

	// Fold a standalone dmsg server into this visor: DMSGSERVERCONF names the
	// dmsg-server config file the separate unit used to run from. That server
	// keeps its OWN key and its own ports.
	if dmsgServerConf != "" {
		conf.Dmsg.Server = &dmsgc.DmsgServerConfig{Enabled: true, ConfigPath: dmsgServerConf}
	} else if dmsgServerOwnKey {
		// DMSGSERVER runs the server on the VISOR's key instead, so the host has
		// one identity and one discovery entry carrying both roles. Leaving
		// LocalAddress empty shares the visor's transport port, so no second
		// port is opened and none has to be forwarded — which also means
		// TRANSPORTPORT should be pinned to a port that is actually reachable.
		conf.Dmsg.Server = &dmsgc.DmsgServerConfig{
			Enabled:       true,
			PublicAddress: dmsgServerPublicAddr,
			WSTLSAddress:  dmsgServerWSTLSAddr,
		}
		if deploymentHost != "" {
			conf.Dmsg.Server.WSSDomainSuffix = strings.TrimPrefix(deploymentWSSSuffix, ".")
		}
	}

	// Local dmsg relay acceptor. The unix socket is served by default and needs
	// no config, but it is created with the VISOR's uid at 0600 — so on a
	// packaged install (visor as root) a service running as any other user
	// cannot open it, and socket_mode does not help because the group is the
	// visor's. DMSGRELAYADDR gives those services a loopback TCP acceptor
	// instead, where the gate is the key allowlist rather than file
	// permissions. Without these knobs the block could only be hand-edited into
	// the json, and the next autoconfig would drop it — the same trap
	// dmsg.server hit before DMSGSERVER existed.
	if noDmsgRelay {
		off := false
		conf.Dmsg.LocalRelay = &dmsgc.DmsgLocalRelayConfig{Enabled: &off}
	} else if dmsgRelayAddr != "" || dmsgRelayKeys != "" {
		relay := &dmsgc.DmsgLocalRelayConfig{TCPAddress: dmsgRelayAddr}
		for _, k := range strings.FieldsFunc(dmsgRelayKeys, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
			var pk cipher.PubKey
			if err := pk.Set(k); err != nil {
				log.Fatalf("invalid --dmsg-relay-keys entry %q: %v", k, err)
			}
			relay.AllowedKeys = append(relay.AllowedKeys, pk)
		}
		if relay.TCPAddress != "" && len(relay.AllowedKeys) == 0 {
			log.Fatal("--dmsg-relay-addr requires --dmsg-relay-keys: a TCP acceptor has no filesystem gate")
		}
		conf.Dmsg.LocalRelay = relay
	}

	// Configure the skycoin-web wallet. Only emit a block when the operator
	// asked for something — an unconditional block would add noise to every
	// generated config AND freeze today's defaults into the file, so a later
	// change to those defaults would not reach existing configs.
	if noWallet || walletCustody != "" {
		switch walletCustody {
		case "", visorconfig.WalletCustodyBrowser, visorconfig.WalletCustodyDisk, visorconfig.WalletCustodyRemote:
		default:
			log.Fatalf("invalid --wallet-custody %q: want browser, disk or remote", walletCustody)
		}
		if walletCustody == visorconfig.WalletCustodyRemote && walletRemotePK == "" {
			log.Fatal("--wallet-custody=remote requires --wallet-remote <visor-pk>")
		}
		conf.Wallet = &visorconfig.WalletConfig{
			Serve:    !noWallet,
			Custody:  walletCustody,
			Dir:      walletDir,
			RemotePK: walletRemotePK,
		}
	}

	// Configure public visor
	conf.Public = public
	if public {
		regTimeout := visorconfig.Duration(skyenv.PublicVisorRegistrationTimeout)
		if publicVisorRegTimeout != "" {
			d, err := time.ParseDuration(publicVisorRegTimeout)
			if err != nil {
				log.WithError(err).Fatal("Failed to parse registration timeout")
			}
			regTimeout = visorconfig.Duration(d)
		}
		maxTp := visorconfig.PublicVisorMaxTransports
		if publicVisorMaxTransports > 0 {
			maxTp = publicVisorMaxTransports
		}
		conf.PublicVisorConfig = &visorconfig.PublicVisorConfig{
			RegistrationTimeout: regTimeout,
			MaxTransports:       maxTp,
		}
	}
}

// configureHypervisor sets up hypervisor PKs, dmsgpty whitelist, survey
// whitelist, and package/user-specific config paths.
// wsPeers is --ws-peer: peers reached over a WebSocket transport at an address
// the operator names, "<pk>@<ws(s)://…>". It is the unresolved WS dial — as stcp
// is to stcpr — for a peer whose address is already known and never published:
// the desk a hypervisor serves reaches that hypervisor at its own origin.
var wsPeers string

// keepPersistentTransports carries over on a regen the transports set from the
// dashboard or "config set", and the pty fs mounts. WebSocket transports come
// from WSPEERS, so they are not kept.
func keepPersistentTransports() {
	if !regenerate || oldConfCache == nil {
		return
	}
	for _, pt := range oldConfCache.PersistentTransports {
		if pt.NetType != tptypes.WS {
			conf.PersistentTransports = append(conf.PersistentTransports, pt)
		}
	}
	conf.PtyFsMounts = oldConfCache.PtyFsMounts
}

// keepUserKeys carries the operator's own survey, route setup and transport
// setup keys over a regenerate. They are set with config set and have no
// skywire.conf variable, unlike the deployment lists beside them.
func keepUserKeys() {
	if !regenerate || oldConfCache == nil {
		return
	}
	conf.UserSurveyWhitelist = oldConfCache.UserSurveyWhitelist
	if conf.Routing != nil && oldConfCache.Routing != nil {
		conf.Routing.UserRouteSetupNodes = oldConfCache.Routing.UserRouteSetupNodes
	}
	if conf.Transport != nil && oldConfCache.Transport != nil {
		conf.Transport.UserTransportSetupPKs = oldConfCache.Transport.UserTransportSetupPKs
	}
}

// keepAutoconnect carries the autoconnect limits over a regenerate: they are
// set live with config set and have no skywire.conf variable.
func keepAutoconnect() {
	if regenerate && oldConfCache != nil && conf.Transport != nil && oldConfCache.Transport != nil {
		conf.Transport.Autoconnect = oldConfCache.Transport.Autoconnect
	}
}

// keepTCPNotSentLowat carries transport.tcp_notsent_lowat over a regenerate:
// it is set live with config set and has no skywire.conf variable.
func keepTCPNotSentLowat() {
	if regenerate && oldConfCache != nil && conf.Transport != nil && oldConfCache.Transport != nil {
		conf.Transport.TCPNotSentLowat = oldConfCache.Transport.TCPNotSentLowat
	}
}

// keepNetworkWatch carries the network watcher periods and policy over a
// regenerate: they are set live with config set and have no skywire.conf variable.
func keepNetworkWatch() {
	if regenerate && oldConfCache != nil && conf.Transport != nil && oldConfCache.Transport != nil {
		conf.Transport.NetworkWatchInterval = oldConfCache.Transport.NetworkWatchInterval
		conf.Transport.PublicIPCheckInterval = oldConfCache.Transport.PublicIPCheckInterval
		conf.Transport.Network = oldConfCache.Transport.Network
	}
}

// configureWSPeers pins each --ws-peer in transport.ws_table (the dialer
// consults the table before the address resolver) and lists it as a persistent
// transport, so the visor opens it at boot and re-dials it when it drops.
func configureWSPeers(log *logging.Logger) {
	if strings.TrimSpace(wsPeers) == "" {
		return
	}
	for spec := range strings.SplitSeq(wsPeers, ",") {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		at := strings.IndexByte(spec, '@')
		if at <= 0 || at == len(spec)-1 {
			log.Fatalf("--ws-peer %q: want <pk>@<ws(s)://host[:port]/path>", spec)
		}
		var pk cipher.PubKey
		if err := pk.Set(spec[:at]); err != nil {
			log.WithError(err).Fatalf("--ws-peer %q: invalid public key", spec)
		}
		url := spec[at+1:]
		if !strings.HasPrefix(url, "ws://") && !strings.HasPrefix(url, "wss://") {
			log.Fatalf("--ws-peer %q: address must start with ws:// or wss://", spec)
		}
		if conf.Transport == nil {
			conf.Transport = &visorconfig.Transport{}
		}
		if conf.Transport.WSTable == nil {
			conf.Transport.WSTable = map[cipher.PubKey]string{}
		}
		conf.Transport.WSTable[pk] = url
		pt := tspec.PersistentTransports{PK: pk, NetType: tptypes.WS}
		if !slices.Contains(conf.PersistentTransports, pt) {
			conf.PersistentTransports = append(conf.PersistentTransports, pt)
		}
	}
}

func configureHypervisor(log *logging.Logger) {
	// Manipulate Hypervisor PKs
	conf.Hypervisors = make([]cipher.PubKey, 0)
	if hypervisorPKs != "" {
		keys := strings.SplitSeq(hypervisorPKs, ",")
		for key := range keys {
			if key != "" {
				keyParsed, err := coinCipher.PubKeyFromHex(strings.TrimSpace(key))
				if err != nil {
					log.WithError(err).Fatalf("Failed to parse hypervisor public key: %s.", key)
				}
				if key != conf.PK.Hex() {
					conf.Hypervisors = append(conf.Hypervisors, cipher.PubKey(keyParsed))
				} else {
					// setting the same public key as the current visor for a remote hypervisor is a weird misconfiguration
					// the intention was likely to configure this visor as the hypervisor
					hypervisor = true
				}
			}
		}
	}
	// Local hypervisor setting
	// Always include hypervisor config (for runtime enable/disable).
	// The Enable field controls whether it auto-starts.
	{
		config := visorconfig.GenerateWorkDirConfig()
		config.Enable = hypervisor
		if hvDeskAddr != "" {
			config.DeskAddr = hvDeskAddr
		}
		config.EnablePKEndpoint = enablePKEndpoint
		if hvHTTPAddr != "" {
			config.HTTPAddr = hvHTTPAddr
		}
		// Embedded LAN/WAN DMSG server. Implicit-on whenever this
		// visor is also a hypervisor — the hypervisor's
		// responsibility to its managed visors implies it provides
		// the DMSG relay. Operators who want a hypervisor WITHOUT
		// the embedded server can drop the
		// `hypervisor.lan_dmsg_server.enable` boolean in
		// /opt/skywire/skywire.json post-gen; that path is
		// expected to be vanishingly rare so it's not exposed via
		// a config-gen flag.
		if hypervisor {
			// Generate the LAN DMSG server keypair eagerly. The struct's
			// `pk`/`sk` json tags use `omitempty` but encoding/json does
			// NOT treat a zero-valued fixed-size byte array as empty, so
			// without explicit keys here the marshaled config emits
			// `"sk": "0000...0000"`. Re-reading that config back fails
			// because cipher.SecKey.UnmarshalText calls SecKeyFromHex →
			// NewSecKey → secp256k1.VerifySeckey which rejects all-zero
			// keys with ErrInvalidSecKey. The lan-dmsg server needs a
			// stable keypair anyway (the type's docstring even says it's
			// persisted across restarts), so generating it at gen time
			// is the cleanest path.
			lanPK, lanSK := cipher.GenerateKeyPair()
			config.LANDmsgServer = keepLANDmsgServer(&visorconfig.LANDmsgServerConf{
				Enable:        true,
				Port:          lanDmsgPort,
				PublicAddress: lanDmsgPublicAddress,
				PK:            lanPK,
				SK:            lanSK,
			})
		}
		config.UIDisable = hvUIDisable
		conf.Hypervisor = &config
	}

	// Manipulate dmsgpty whitelist PKs
	conf.Pty.Whitelist = make([]cipher.PubKey, 0)
	if dmsgptyWlPKs != "" {
		keys := strings.SplitSeq(dmsgptyWlPKs, ",")
		for key := range keys {
			if key != "" {
				keyParsed, err := coinCipher.PubKeyFromHex(strings.TrimSpace(key))
				if err != nil {
					log.WithError(err).Fatalf("Failed to parse Dmsgpty Whitelist public key: %s.", key)
				}
				conf.Pty.Whitelist = append(conf.Pty.Whitelist, cipher.PubKey(keyParsed))
			}
		}
	}
	// set survey collection whitelist - will include by default hypervisors & dmsgpty whitelisted keys
	conf.SurveyWhitelist = services.SurveyWhitelist
	// set package-specific config paths
	if pkgEnv {
		pkgConfig := visorconfig.PackageConfig()
		conf.LocalPath = pkgConfig.LocalPath
		conf.Launcher.BinPath = pkgConfig.LauncherBinPath
		conf.Transport.LogStore.Location = pkgConfig.LocalPath + "/" + skyenv.TpLogStore
		if conf.Hypervisor != nil {
			conf.Hypervisor.EnableAuth = pkgConfig.Hypervisor.EnableAuth
			conf.Hypervisor.DBPath = pkgConfig.Hypervisor.DbPath
		}
	}
	// set config paths for the user space
	if usr {
		usrConfig := visorconfig.UserConfig()
		conf.LocalPath = usrConfig.LocalPath
		conf.Launcher.BinPath = usrConfig.LauncherBinPath
		conf.Transport.LogStore.Location = usrConfig.LocalPath + "/" + skyenv.TpLogStore
		if conf.Hypervisor != nil {
			conf.Hypervisor.EnableAuth = usrConfig.Hypervisor.EnableAuth
			conf.Hypervisor.DBPath = usrConfig.Hypervisor.DbPath
		}
	}
}

// buildCoinNodes parses the --coin-nodes CSV (${COIN_NODES[@]}) into
// visorconfig.CoinNodeConfig entries. Each spec is "<local_addr>" or
// "<local_addr>@<dmsg_port>", where local_addr is the node's HTTP API on this
// host (host:port). When the dmsg port is omitted it defaults to local_addr's
// TCP port — so "127.0.0.1:6420" is advertised on dmsg port 6420. Whitelist is
// not expressible via the flag (public read-mostly coin APIs are the common
// case); edit the config directly to restrict peers. Returns nil for empty.
func buildCoinNodes() ([]visorconfig.CoinNodeConfig, error) {
	specs := splitCSV(coinNodes)
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]visorconfig.CoinNodeConfig, 0, len(specs))
	for _, s := range specs {
		addr := s
		var dport uint64
		if at := strings.LastIndex(s, "@"); at >= 0 {
			addr = s[:at]
			p, err := strconv.ParseUint(s[at+1:], 10, 16)
			if err != nil {
				return nil, fmt.Errorf("coin-nodes: invalid dmsg port in %q: %w", s, err)
			}
			dport = p
		}
		_, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("coin-nodes: invalid local_addr %q (want host:port): %w", addr, err)
		}
		if dport == 0 {
			p, err := strconv.ParseUint(portStr, 10, 16)
			if err != nil {
				return nil, fmt.Errorf("coin-nodes: invalid port in %q: %w", addr, err)
			}
			dport = p
		}
		out = append(out, visorconfig.CoinNodeConfig{LocalAddr: addr, DmsgPort: uint16(dport)})
	}
	return out, nil
}

// buildSkycoinDaemonApps emits the AppConfig slice for skycoin-daemon
// instances based on the SKYCOIND_* knobs.
//
// Two paths:
//
//   - Multi-instance: SKYCOIND_INSTANCES is non-empty. Each entry is
//     either the literal "skycoin" (built-in defaults, no FIBER_TOML)
//     or a path to a fiber.toml. Emits one AppConfig per entry with
//     auto-allocated --port (base 6420, step +2) and --data-dir.
//     SKYCOIND_FLAGS is appended to every instance's args (and
//     validated to not redefine --port or --data-dir, which the
//     auto-allocator owns). SKYCOIND_FIBER_TOML / SKYCOIND_API_SETS
//     are silently ignored on this path — they're the legacy single-
//     instance knobs.
//
//   - Legacy single-instance: SKYCOIND_INSTANCES empty. Emits the
//     historical single AppConfig with skyenv.SkycoinDaemonName, args
//     from --skycoindapi, env from --skycoindfiber. AutoStart driven
//     by --skycoind. Always emitted (even when --skycoind=false) so
//     operators can toggle autostart at runtime via the Apps tab.
//
// Returns an error on flag-validation failure; the caller should
// surface it to log.Fatal so config-gen aborts cleanly.
func buildSkycoinDaemonApps() ([]appserver.AppConfig, error) {
	insts := splitCSV(skycoinDaemonInstances)

	if len(insts) == 0 {
		// Legacy single-instance path — emit the daemon entry
		// regardless of SKYCOIND so the Apps tab can flip it on.
		// Default flags expose the full GUI API surface (so the
		// thin-client wallet has everything it needs to talk to
		// this daemon) and run at debug log level (this is dev
		// territory — terse default-skycoin logging hides
		// problems). Operator can override via the universal
		// settings panel or --skycoindapi for the GUI flag alone.
		// Port and data-dir are deliberately omitted: skycoin's
		// own defaults (6420 + ~/.skycoin) are sensible for the
		// single-instance case.
		apiSets := "--enable-all-api-sets=true"
		if skycoinDaemonAPISets != "" {
			apiSets = "--enable-api-sets=" + skycoinDaemonAPISets
		}
		args := []string{"skycoin", "daemon", apiSets, "--log-level=debug"}
		var env []string
		if skycoinDaemonFiber != "" {
			env = append(env, "FIBER_TOML="+skycoinDaemonFiber)
		}
		return []appserver.AppConfig{{
			Name:      skyenv.SkycoinDaemonName,
			Binary:    "skywire",
			AutoStart: skycoinDaemonEnable,
			Port:      routing.Port(skyenv.SkycoinDaemonPort),
			Args:      args,
			User:      skycoinDaemonUser,
			Env:       env,
		}}, nil
	}

	// Multi-instance path — validate and emit.
	flagsToks, err := splitDaemonFlags(skycoinDaemonFlags)
	if err != nil {
		return nil, fmt.Errorf("--skycoindflags: %w", err)
	}
	flagsToks = daemonFlagsRename(flagsToks)
	for _, t := range flagsToks {
		if t == "--port" || strings.HasPrefix(t, "--port=") ||
			t == "--web-interface-port" || strings.HasPrefix(t, "--web-interface-port=") ||
			t == "--data-dir" || strings.HasPrefix(t, "--data-dir=") {
			return nil, fmt.Errorf("--skycoindflags must not contain --port, --web-interface-port or --data-dir, which differ per instance")
		}
	}

	const basePort = 6420 // skycoin daemon's default HTTP port
	const portStep = 2    // +2 leaves the daemon's RPC port slot free per instance

	out := make([]appserver.AppConfig, 0, len(insts))
	usedNames := make(map[string]bool, len(insts))
	for i, raw := range insts {
		name, fiberPath, err := parseDaemonInstance(raw)
		if err != nil {
			return nil, fmt.Errorf("--skycoindinstances entry %d (%q): %w", i, raw, err)
		}
		appName := skyenv.SkycoinDaemonName + "-" + name
		if usedNames[appName] {
			return nil, fmt.Errorf("--skycoindinstances duplicate instance name %q", name)
		}
		usedNames[appName] = true

		port := basePort + i*portStep
		dataDir := filepath.Join(conf.LocalPath, appName)

		// Multi-instance: --port and --data-dir MUST differ per
		// instance so they're auto-allocated regardless. The same
		// "open the GUI API + log debug" defaults the single-
		// instance path uses apply here too. SKYCOIND_FLAGS
		// layers on top.
		args := []string{"skycoin", "daemon",
			"--web-interface-port", fmt.Sprintf("%d", port),
			"--data-dir", dataDir,
			"--enable-all-api-sets=true",
			"--log-level=debug",
		}
		args = append(args, flagsToks...)

		var env []string
		if fiberPath != "" {
			env = append(env, "FIBER_TOML="+fiberPath)
		}

		// Skywire app port: keep stepping by 1 from the legacy
		// SkycoinDaemonPort so multiple instances each have a
		// unique slot inside the visor's app-port space.
		appPort := routing.Port(int(skyenv.SkycoinDaemonPort) + i)

		out = append(out, appserver.AppConfig{
			Name:      appName,
			Binary:    "skywire",
			AutoStart: skycoinDaemonEnable,
			Port:      appPort,
			Args:      args,
			User:      skycoinDaemonUser,
			Env:       env,
		})
	}
	return out, nil
}

// parseDaemonInstance maps a SKYCOIND_INSTANCES entry to an
// (instance-name, fiber.toml-path) pair. The literal "skycoin"
// produces ("skycoin", "") — built-in defaults. Any other value is
// treated as a fiber.toml path; the name is the basename without
// the .toml suffix.
func parseDaemonInstance(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("empty entry")
	}
	if raw == "skycoin" {
		return "skycoin", "", nil
	}
	base := filepath.Base(raw)
	base = strings.TrimSuffix(base, ".toml")
	if base == "" || base == "." || base == "/" {
		return "", "", fmt.Errorf("can't derive instance name from path")
	}
	return base, raw, nil
}

// splitCSV splits a comma-separated string into trimmed, non-empty
// tokens. scriptExecArray's bash-array expansion lands here.
func splitCSV(s string) []string {
	out := []string{}
	for t := range strings.SplitSeq(s, ",") {
		t = strings.TrimSpace(t)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// splitDaemonFlags applies a tiny shell-like tokenizer to the
// SKYCOIND_FLAGS string so values quoted with " ... " stay intact.
// Wraps the same parser used for the on-disk config file.
func splitDaemonFlags(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	return visorconfig.SplitArgs(s)
}

// skychatExternalArgs builds the launcher Args slice for the skychat
// app under external-apps mode (apps run as separate `skywire app`
// invocations). When pair is true the chat-app gets --pair-enable,
// which opens its pair-RPC channel to the visor and is required for
// group chat (#2580 federated send, #2585 admin mirror feeds) to
// actually propagate messages.
func skychatExternalArgs(addr string, pair bool) []string {
	args := []string{"app", "skychat", "--addr", addr}
	if pair {
		args = append(args, "--pair-enable")
	}
	return args
}

// skychatInternalArgs builds the launcher Args for skychat under the (default)
// internal-apps mode: apps run inside the visor process. The external-mode
// "app skychat" prefix is dropped (the launcher routes by app Name); the
// --addr it binds is the same one the external form uses, so the local UI,
// `skywire cli skychat`, and `skywire cli visor doctor` all find skychat in
// the same place whichever mode the config was generated in.
//
// Running in-process does not require giving up the port: skychat publishes
// its mux to the visor's control surface either way, so the hypervisor keeps
// its no-loopback path to the same handler this listener serves.
//
// portless drops the listener entirely — no TCP port, hypervisor-only access.
// Opt-in, because "the app is running but nothing answers on its address" is
// a surprising default to hand someone.
func skychatInternalArgs(addr string, pair, portless bool) []string {
	args := []string{"--addr", addr}
	if portless {
		args = []string{"--portless"}
	}
	if pair {
		args = append(args, "--pair-enable")
	}
	return args
}

// skycoinWebNoPort as SKYCOINWEBADDR opens no port. The internal app is then
// served only by the hypervisor, under /wallet/.
const skycoinWebNoPort = "none"

// skycoinWebFlags builds the skycoin-web flags shared by the external-launch
// form (`skywire app skycoin web <flags>`) and the internal launcher app
// (RunSkycoinWeb, handed the flags directly), so it launches the same way on a
// native visor and in a browser tab. An external process cannot be served by
// the hypervisor, so it keeps a port even when SKYCOINWEBADDR says none.
func skycoinWebFlags(external bool) (flags []string) {
	addr := skycoinWebAddr
	if addr == skycoinWebNoPort && external {
		addr = "127.0.0.1:8002"
	}
	switch {
	case addr == skycoinWebNoPort:
		flags = append(flags, "--no-listen")
	case addr != "":
		if h, p, err := net.SplitHostPort(addr); err == nil {
			flags = append(flags, "--host", h, "--port", p)
		}
	}
	nodeURLs := skycoinWebNodeURLs
	if strings.TrimSpace(nodeURLs) == "" && (enableDmsgWeb || enableSkynetWeb) {
		// No explicit SKYCOINWEBNODES and a resolving proxy is enabled →
		// default to the deployment skycoin node over the mesh (same PK:port
		// as services-config.json prod.skycoin_node_dmsg and the wasm
		// wallet's defaultCoinNode; here as an http URL the proxy resolves).
		nodeURLs = "http://039a6d1e3c237f5f05b78ec19e9f31a007f84835d7ef1e812876102281d1db74c1.dmsg:6420"
	}
	for u := range strings.SplitSeq(nodeURLs, ",") {
		if u = strings.TrimSpace(u); u != "" {
			flags = append(flags, "--node-url", u)
		}
	}
	if skycoinWebWalletDir != "" {
		flags = append(flags, "--wallet-dir", skycoinWebWalletDir)
	}
	// dmsgweb (:4445) auto-chains skynetweb, so it's the single entry point
	// when both are on; skynetweb-only uses :4446.
	if enableDmsgWeb || enableSkynetWeb {
		proxy := "socks5://127.0.0.1:4445"
		if !enableDmsgWeb && enableSkynetWeb {
			proxy = "socks5://127.0.0.1:4446"
		}
		// A flag, not HTTP_PROXY: an internal app's env is set for the whole
		// visor process.
		flags = append(flags, "--socks5-proxy", proxy)
	}
	if skycoinWebElectrum != "" {
		flags = append(flags, "--btc-electrum-url", skycoinWebElectrum)
	}
	return flags
}

// configureApps sets up launcher app configurations (internal or external),
// handles app disable/enable flags, and configures VPN/proxy app settings.
func configureApps(log *logging.Logger) {
	chatAddr := skychatAddr
	socksClientAddr := skyenv.SkysocksClientAddr

	// App config settings
	if externalApps {
		// External apps configuration (apps run as separate processes)
		apps := []appserver.AppConfig{
			{
				Name:      skyenv.VPNClientName,
				Binary:    "skywire",
				AutoStart: false,
				Port:      routing.Port(skyenv.VPNClientPort),
				Args:      append([]string{"app", "vpn-client"}, "--dns", dnsServer),
			},
			{
				Name:      skyenv.SkychatName,
				Binary:    "skywire",
				AutoStart: skychatEnable,
				Port:      routing.Port(skyenv.SkychatPort),
				// --pair-enable opens the chat-app ↔ visor pair-RPC
				// channel that group chat needs for the per-partner
				// CXO feeds (#2580 federated send + #2585 admin mirror)
				// and for `cli skychat group history` to work. Without
				// it the chat-app's /status reports
				// `groups_error: pair-rpc-disabled` and group SSE events
				// don't reach listeners. Default-on via SKYCHATPAIR
				// (overridable in /etc/skywire.conf).
				Args: skychatExternalArgs(chatAddr, skychatPairEnable),
			},
			{
				// RestartPolicy on-failure so a crashed skysocks server self-recovers
				// instead of leaving a ZOMBIE exit: still advertised in SD and still
				// accepting route setup at the router, but with no app on port 3 to
				// complete the handshake — every client then times out on it. Without
				// this a single crash strands the exit until the operator restarts the
				// visor. (A clean operator stop still respects intent — on-failure only
				// relaunches on a non-nil exit error.)
				Name:          skyenv.SkysocksName,
				Binary:        "skywire",
				AutoStart:     proxyServerEnable,
				Port:          routing.Port(skyenv.SkysocksPort),
				Args:          []string{"app", "skysocks", "serve"},
				RestartPolicy: string(appcommon.RestartOnFailure),
			},
			{
				Name:          skyenv.SkysocksClientName,
				Binary:        "skywire",
				AutoStart:     false,
				Port:          routing.Port(skyenv.SkysocksClientPort),
				Args:          append([]string{"app", "skysocks-client"}, "--addr", socksClientAddr),
				RestartPolicy: string(appcommon.RestartOnFailure),
			},
			{
				// Same reasoning as skysocks: a crashed vpn-server shouldn't strand the
				// exit — recover it on failure.
				Name:          skyenv.VPNServerName,
				Binary:        "skywire",
				AutoStart:     vpnServerEnable,
				Port:          routing.Port(skyenv.VPNServerPort),
				Args:          []string{"app", "vpn-server"},
				RestartPolicy: string(appcommon.RestartOnFailure),
			},
			{
				// Local LAN/WiFi gateway that NATs downstream clients into the
				// vpn-client tunnel. Off by default; enabled via --servevpnrouter
				// (VPNROUTER) and needs a downstream interface (--vpnrouter-lan-ifc).
				Name:      skyenv.VPNRouterName,
				Binary:    "skywire",
				AutoStart: vpnRouterEnable,
				Port:      routing.Port(skyenv.VPNRouterPort),
				Args:      vpnRouterArgs([]string{"app", "vpn-router"}),
			},
			{
				// .dmsg and .skynet names for every program on this host. Off by
				// default, since it takes a tun and a share of the host DNS.
				Name:      skyenv.SkyDNSName,
				Binary:    "skywire",
				AutoStart: skyDNSEnable,
				Port:      routing.Port(skyenv.SkyDNSPort),
				Args:      skydnsArgs([]string{"app", "skydns"}),
			},
			{
				Name:      skyenv.SkydexMarketName,
				Binary:    "skywire",
				AutoStart: false,
				Port:      routing.Port(skyenv.SkydexMarketPort),
				Args:      []string{"app", "skydex-market", "--addr", skyenv.SkydexMarketAddr},
			},
			{
				Name:      skyenv.SkydexClientName,
				Binary:    "skywire",
				AutoStart: false,
				Port:      routing.Port(skyenv.SkydexClientPort),
				// --market-port is sourced from the same constant as the market
				// app's routing Port above, so the client always dials where the
				// market listens (single source of truth).
				Args: []string{"app", "skydex-client", "--addr", skyenv.SkydexClientAddr, "--market-port", strconv.Itoa(int(skyenv.SkydexMarketPort))},
			},
		}
		// Skycoin daemon — full node, syncs the chain locally. May
		// emit one entry (legacy single-instance) or N (one per
		// SKYCOIND_INSTANCES entry). Each multi-instance entry gets
		// auto-allocated --port + --data-dir and a FIBER_TOML env
		// when the entry is a fiber.toml path.
		daemons, derr := buildSkycoinDaemonApps()
		if derr != nil {
			log.WithError(derr).Fatal("invalid skycoin daemon configuration")
		}
		apps = append(apps, daemons...)

		// Skycoin thin-client web wallet. AutoStart driven by
		// SKYCOINWEB. SKYCOINWEBNODES is a CSV → repeated
		// --node-url flags so the wallet can multi-coin-browse
		// (default skycoin + fibercoins). The User= field lets
		// the wallet drop to the operator's UID so the wallet dir
		// is writable even when the visor itself runs as _skywire.
		// External-launch form: `skywire app skycoin web <flags>` (Binary=skywire),
		// under the same `skywire app <name>` namespace as the other apps.
		// Opt-in — the default is the internal launcher app in the else branch.
		webFlags := skycoinWebFlags(true)
		webArgs := append([]string{"app", "skycoin", "web"}, webFlags...)
		apps = append(apps, appserver.AppConfig{
			Name:      skyenv.SkycoinWebName,
			Binary:    "skywire",
			AutoStart: skycoinWebEnable,
			Port:      routing.Port(skyenv.SkycoinWebPort),
			Args:      webArgs,
			User:      skycoinWebUser,
		})

		conf.Launcher.Apps = apps
	} else {
		// Internal apps configuration (default - apps run within visor process)
		swFlags := skycoinWebFlags(false)
		conf.Launcher.Apps = []appserver.AppConfig{
			{
				Name:      skyenv.VPNClientName,
				AutoStart: false,
				Port:      routing.Port(skyenv.VPNClientPort),
				Args:      []string{"--dns", dnsServer},
			},
			{
				Name:      skyenv.SkychatName,
				AutoStart: skychatEnable,
				Port:      routing.Port(skyenv.SkychatPort),
				// --pair-enable opens chat-app ↔ visor pair-RPC for
				// group chat. See the external-apps branch above for
				// the rationale; mirrored here so internal-apps
				// generated configs behave the same — as is --addr,
				// so skychat answers on the same place in both modes.
				Args: skychatInternalArgs(chatAddr, skychatPairEnable, skychatPortless),
			},
			{
				Name:      skyenv.SkysocksName,
				AutoStart: proxyServerEnable,
				Port:      routing.Port(skyenv.SkysocksPort),
				Args:      []string{},
			},
			{
				Name:      skyenv.SkysocksClientName,
				AutoStart: false,
				Port:      routing.Port(skyenv.SkysocksClientPort),
				Args:      []string{"--addr", socksClientAddr},
			},
			{
				Name:      skyenv.VPNServerName,
				AutoStart: vpnServerEnable,
				Args:      []string{},
				Port:      routing.Port(skyenv.VPNServerPort),
			},
			{
				// Local LAN/WiFi gateway that NATs downstream clients into the
				// vpn-client tunnel. Off by default; enabled via --servevpnrouter
				// (VPNROUTER) with a downstream interface (--vpnrouter-lan-ifc).
				Name:      skyenv.VPNRouterName,
				AutoStart: vpnRouterEnable,
				Args:      vpnRouterArgs(nil),
				Port:      routing.Port(skyenv.VPNRouterPort),
			},
			{
				Name:      skyenv.SkyDNSName,
				AutoStart: skyDNSEnable,
				Args:      skydnsArgs(nil),
				Port:      routing.Port(skyenv.SkyDNSPort),
			},
			{
				Name:      skyenv.SkydexMarketName,
				AutoStart: false,
				Args:      []string{"--addr", skyenv.SkydexMarketAddr},
				Port:      routing.Port(skyenv.SkydexMarketPort),
			},
			{
				Name:      skyenv.SkydexClientName,
				AutoStart: false,
				// --market-port from the same constant as the market's routing Port,
				// so the client always dials where the market listens.
				Args: []string{"--addr", skyenv.SkydexClientAddr, "--market-port", strconv.Itoa(int(skyenv.SkydexMarketPort))},
				Port: routing.Port(skyenv.SkydexClientPort),
			},
			{
				// skycoin-web thin-client wallet as an INTERNAL app — Binary
				// empty → RunSkycoinWeb (cmd/apps/skycoin-web/commands). This
				// is the default; the same internal path serves it on the wasm
				// visor. External (`skywire skycoin web`) is the opt-in above.
				//
				// IMPORTANT — User= is a NO-OP for an internal app. Internal
				// apps run IN the visor process (RunModeInternal AppFunc), so
				// there is no child process to setuid: on a root visor (common,
				// for VPN + root pty) an internal skycoin-web IS root, and any
				// wallet dir it writes lands under root's HOME
				// (/root/.skycoin/wallets). To actually drop to SKYCOINWEBUSER
				// and write wallets under that user's HOME, run skycoin-web
				// EXTERNAL (the --external-apps branch above), which the
				// launcher spawns as a separate process and can setuid. The
				// default (no --wallet-dir) sidesteps this entirely: skycoin-web
				// runs web-only, wallets live in browser storage — same as the
				// wasm visor.
				Name:      skyenv.SkycoinWebName,
				AutoStart: skycoinWebEnable,
				Port:      routing.Port(skyenv.SkycoinWebPort),
				Args:      swFlags,
				User:      skycoinWebUser,
			},
		}
	}

	// Fibercoin node discovery (servicedisc.ServiceTypeCoin). Independent
	// of the apps mode above — the node runs on its own; the visor only
	// forwards + advertises it. See pkg/visor/init_coinnode.go.
	coinNodeCfgs, cnErr := buildCoinNodes()
	if cnErr != nil {
		log.WithError(cnErr).Fatal("invalid coin-nodes configuration")
	}
	conf.CoinNodes = coinNodeCfgs

	// On regen, fold the previous config's apps back in so a regenerate
	// updates-in-place instead of wiping the operator's setup: custom apps
	// (added by hand) survive, and the operator's per-app toggles are kept —
	// while brand-new default apps (added since the old config was written)
	// still appear. Runs before --disable-apps so an explicit disable still
	// wins over a preserved entry.
	mergeExistingApps(log)

	// Disable apps --disable-apps flag
	if disableApps != "" {
		apps := strings.Split(disableApps, ",")
		appsSlice := make(map[string]bool)
		for _, app := range apps {
			appsSlice[strings.TrimSpace(app)] = true
		}
		var newConfLauncherApps []appserver.AppConfig
		for _, app := range conf.Launcher.Apps {
			if _, ok := appsSlice[app.Name]; !ok {
				newConfLauncherApps = append(newConfLauncherApps, app)
			}
		}
		conf.Launcher.Apps = newConfLauncherApps
	}
	// add example applications to the config
	if addExampleApps {
		exampleApps := []appserver.AppConfig{
			{
				Name:      skyenv.ExampleServerName,
				AutoStart: false,
				Port:      routing.Port(skyenv.ExampleServerPort),
			},
		}
		newConfLauncherApps := append(conf.Launcher.Apps, exampleApps...)
		conf.Launcher.Apps = newConfLauncherApps
	}

	if addVPNServerWhitelist != "" {
		changeAppsConfig(conf, "vpn-server", "--whitelist", addVPNServerWhitelist)
	}
	if setVPNServerNetIfc != "" {
		changeAppsConfig(conf, "vpn-server", "--netifc", setVPNServerNetIfc)
	}
	switch setVPNServerSecure {
	case "true":
		changeAppsConfig(conf, "vpn-server", "--secure", setVPNServerSecure)
	case "false":
		changeAppsConfig(conf, "vpn-server", "--secure", setVPNServerSecure)
	}
	switch setVPNServerAutostart {
	case "true":
		for i, app := range conf.Launcher.Apps {
			if app.Name == "vpn-server" {
				conf.Launcher.Apps[i].AutoStart = true
			}
		}
	case "false":
		for i, app := range conf.Launcher.Apps {
			if app.Name == "vpn-server" {
				conf.Launcher.Apps[i].AutoStart = false
			}
		}
	}
	noServerAppsOn(runtime.GOOS, conf.Launcher.Apps)

	switch setVPNClientKillswitch {
	case "true":
		changeAppsConfig(conf, "vpn-client", "--killswitch", setVPNClientKillswitch)
	case "false":
		changeAppsConfig(conf, "vpn-client", "--killswitch", setVPNClientKillswitch)
	}
	if addVPNClientSrv != "" {
		keyParsed, err := coinCipher.PubKeyFromHex(strings.TrimSpace(addVPNClientSrv))
		if err != nil {
			log.WithError(err).Fatalf("Failed to parse hypervisor private key: %s.", addVPNClientSrv)
		}
		changeAppsConfig(conf, "vpn-client", "--srv", keyParsed.Hex())
	}
	if addSkysocksClientSrv != "" {
		keyParsed, err := coinCipher.PubKeyFromHex(strings.TrimSpace(addSkysocksClientSrv))
		if err != nil {
			logger.WithError(err).Fatalf("Failed to parse public key: %s.", addSkysocksClientSrv)
		}
		changeAppsConfig(conf, "skysocks-client", "--srv", keyParsed.Hex())
	}
	if proxyServerWhitelist != "" {
		changeAppsConfig(conf, "skysocks", "--whitelist", proxyServerWhitelist)
	}

	if enableProxyClientAutostart {
		for i, app := range conf.Launcher.Apps {
			if app.Name == "skysocks-client" {
				conf.Launcher.Apps[i].AutoStart = true
				// An autostarted proxy client is meant to stay connected:
				// reconnect in-process (serving the status page during the gap)
				// instead of exiting on total collapse and paying a full proc
				// restart + re-dial per RestartOnFailure cycle.
				reconnect := slices.Contains(conf.Launcher.Apps[i].Args, "--reconnect")
				if !reconnect {
					conf.Launcher.Apps[i].Args = append(conf.Launcher.Apps[i].Args, "--reconnect")
				}
			}
		}
	}
	if hypervisor {
		// Disable hypervisor UI authentication --disable-auth flag
		if disableAuth {
			conf.Hypervisor.EnableAuth = false
		}
		// Enable hypervisor UI authentication --enable-auth flag
		if enableAuth {
			conf.Hypervisor.EnableAuth = true
		}
		// First run: the UI password gate is on unless the operator said
		// --disable-auth. A regen keeps whatever the existing config has (the
		// reset stays `skywire cli visor hv passwd --force`, on the board). Not
		// in a browser tab: its visor keeps no users.db across reloads, so a
		// forced gate there would demand a new password every load.
		if !regenerate && !disableAuth && skyenv.OS != "js" {
			conf.Hypervisor.EnableAuth = true
		}
		// A regen keeps the gate as the existing config has it — the default
		// config is rebuilt from scratch and would otherwise reset an operator's
		// --noauth to the platform default on every autoconfig run.
		if regenerate && !disableAuth && !enableAuth && oldConfCache != nil && oldConfCache.Hypervisor != nil {
			conf.Hypervisor.EnableAuth = oldConfCache.Hypervisor.EnableAuth
		}
		// HVAUTH in skywire.conf is the declarative answer, so it outranks
		// the regen-retain above: an operator who writes it there means it
		// to survive a config rebuild, which is the whole point of the conf
		// file. Explicit --auth/--noauth on the command line still wins, and
		// an unset HVAUTH changes nothing.
		if !disableAuth && !enableAuth {
			applyHVAuthEnv(log)
		}
	} else {
		// The section is written either way, for a hypervisor that is enabled later.
		applyHVAuthEnv(log)
	}
	// Enable hypervisor UI authentication on windows & macos
	if (selectedOS == "win") || (selectedOS == "mac") {
		if hypervisor {
			conf.Hypervisor.EnableAuth = true
		}
	}
}

// configureResolvingProxies populates the dmsg_web / skynet_web
// blocks when --dmsgweb / --skynetweb is set. The visor auto-starts
// each block at boot when Enable=true and (when both are enabled)
// auto-chains dmsgweb → skynetweb so a browser pointed at port 4445
// covers both .dmsg and .skynet traffic.
func configureResolvingProxies(log *logging.Logger) {
	if enableDmsgWeb {
		conf.DmsgWeb = &visorconfig.DmsgWebConfig{
			Enable:        true,
			UpstreamSOCKS: dmsgWebUpstreamSOCKS,
			ProxyAddr:     dmsgWebProxyAddr,
		}
		// A key the deployment already knows — the survey whitelist is the
		// motivating one — cannot rotate, so the resolver has to answer under
		// it. Attaching in-process keeps that identity without a second full
		// dmsg client: one session, no discovery entry. Without this knob the
		// key could only be hand-written into the json, and the next autoconfig
		// would drop it.
		if dmsgWebSecretKey != "" {
			var sk cipher.SecKey
			if err := sk.Set(dmsgWebSecretKey); err != nil {
				logger.WithError(err).Fatal("invalid --dmsgweb-sk")
			}
			conf.DmsgWeb.SecretKey = &sk
		}
	}
	if enableSkynetWeb {
		conf.SkynetWeb = &visorconfig.SkynetWebConfig{
			Enable:        true,
			UpstreamSOCKS: skynetWebUpstreamSOCKS,
			ProxyAddr:     skynetWebProxyAddr,
		}
	}
	// Per-domain upstream rules are written by "skywire cli resolver route", not
	// by config gen, so a regen keeps them.
	if regenerate && oldConfCache != nil {
		if conf.DmsgWeb != nil && oldConfCache.DmsgWeb != nil && len(conf.DmsgWeb.UpstreamRules) == 0 {
			conf.DmsgWeb.UpstreamRules = oldConfCache.DmsgWeb.UpstreamRules
		}
		if conf.SkynetWeb != nil && oldConfCache.SkynetWeb != nil && len(conf.SkynetWeb.UpstreamRules) == 0 {
			conf.SkynetWeb.UpstreamRules = oldConfCache.SkynetWeb.UpstreamRules
		}
	}
	// Resolver HTTPS comes from the conf too, or the next autoconfig drops it.
	if resolverCA != "" {
		crt, key := filepath.Join(resolverCA, "ca.crt"), filepath.Join(resolverCA, "ca.key")
		if conf.DmsgWeb != nil {
			conf.DmsgWeb.TLSMITM, conf.DmsgWeb.TLSCAPath, conf.DmsgWeb.TLSCAKeyPath = true, crt, key
		}
		if conf.SkynetWeb != nil {
			conf.SkynetWeb.TLSMITM, conf.SkynetWeb.TLSCAPath, conf.SkynetWeb.TLSCAKeyPath = true, crt, key
		}
	}
	// The embedded Wisp server runs on every browser visor and no native one;
	// the section only tunes it.
	if wispUpstreamSOCKS != "" {
		conf.Wisp = &visorconfig.WispConfig{UpstreamSOCKS: wispUpstreamSOCKS}
	}
	if enableSkymailBridge {
		conf.SkymailBridge = &visorconfig.SkymailBridgeConfig{
			Enable: true,
			Addr:   skyenv.SkymailBridgeAddr,
			Mode:   "b",
		}
		// skywire.conf only has the switch, so a regen keeps the other settings.
		if regenerate && oldConfCache != nil && oldConfCache.SkymailBridge != nil {
			*conf.SkymailBridge = *oldConfCache.SkymailBridge
			conf.SkymailBridge.Enable = true
		}
	}
	configureExtraResolvers(log)
	configureBrowseOrigin()
}

// configureExtraResolvers turns the --resolvers CSV (${RESOLVERS[@]}) into the
// `resolvers` config list, then validates the WHOLE resolver set — the two
// primaries included — before the config is written.
//
// Validating here rather than only in the visor is the point of doing it at
// all: a port conflict produced by a skywire.conf edit is an operator typo,
// and the moment to say so is while the operator is still looking at the
// terminal that made it. Discovering it later means reading a visor log to
// find out why a proxy that says "running" answers nothing.
func configureExtraResolvers(log *logging.Logger) {
	if strings.TrimSpace(extraResolvers) != "" {
		rs, err := visorconfig.ParseResolverSpecs(extraResolvers)
		if err != nil {
			log.WithError(err).Fatal("invalid resolvers configuration")
		}
		conf.Resolvers = rs
	}
	if err := conf.ValidateResolvers(); err != nil {
		log.WithError(err).Fatal("invalid resolvers configuration")
	}
}

// configureBrowseOrigin enables, by default, the loopback "real-origin" browse
// proxy (pkg/visor/meshproxy.go). Its meshStatusHandler serves the proxy-status
// pages at status-<surface>.<suffix> (e.g. status-skysocks.theskywirenetwork.net) —
// the native counterpart of the wasm visor's browse origin. Suffix defaults to
// the deployment's browse_origin_suffix (".theskywirenetwork.net"), matching the wasm
// surface, so a real single-level wildcard cert *.<suffix> covers the status
// hosts. TLS activates on that loopback listener ONLY when the operator supplies
// --browse-tls-cert/--browse-tls-key (the wildcard PRIVATE KEY is a deployment
// secret and cannot ship in config-gen defaults); until then the listener serves
// plain HTTP on loopback. There is deliberately NO self-signed fallback: a
// self-signed cert would defeat the whole point (warning-free HTTPS via a real
// cert) — the self-signed-leaf path stays on the .skynet TLS-MITM surface
// (SkynetWebConfig.TLSMITM). Opt out with --no-browse-origin.
func configureBrowseOrigin() {
	if noBrowseOrigin {
		return
	}
	suffix := strings.TrimSpace(browseOriginSuffix)
	if suffix == "" {
		suffix = deployment.Prod.BrowseOriginSuffix
	}
	conf.BrowseOrigin = &visorconfig.BrowseOriginConfig{
		Enable:  true,
		Suffix:  suffix,
		TLSCert: browseOriginTLSCert,
		TLSKey:  browseOriginTLSKey,
	}
}

// applyOverrides applies final flag-driven overrides to the config
// (bin_path, version, autoconnect, display IP).
func applyOverrides() {
	// set bin_path for apps from flag
	if binPath != "" {
		conf.Launcher.BinPath = binPath
	}
	// set version of the config file from flag - testing override
	if ver != "" {
		conf.Common.Version = ver
	}
	// Disable autoconnect to public visors
	if disablePublicAutoConn {
		conf.Transport.PublicAutoconnect = false
	}
	// Enable the display of the visor's ip address in service discovery services
	if displayNodeIP {
		conf.Launcher.DisplayNodeIP = true
	}
}

// writeConfigOutput marshals the config to JSON and writes it to a file
// or stdout depending on flags.
func writeConfigOutput(log *logging.Logger) {
	//don't write file with stdout
	if !stdout {
		// Marshal the modified config to JSON with indentation
		jsonData, err := json.MarshalIndent(conf, "", "  ")
		if err != nil {
			log.WithError(err).Fatal("Failed to marshal config to indented JSON")
		}
		if filter := serviceProjectionJQ(); filter != "" {
			jsonData, err = script.Echo(string(jsonData)).JQ(filter).Bytes()
			if err != nil {
				log.Fatalf("Failed to convert config to service config format: %v", err)
			}
			// Re-indent for readable file output
			var data any
			if err = json.Unmarshal(jsonData, &data); err == nil {
				if indented, indentErr := json.MarshalIndent(data, "", "    "); indentErr == nil {
					jsonData = indented
				}
			}
		} else if regenerate {
			jsonData = unknownKeysCarry(log, jsonData)
		}
		// Write the JSON data back to the file
		err = pathutil.FileReplace(confPath, jsonData, configFilePerms)
		if err != nil {
			log.Fatalf("Failed to write config file: %v", err)
		}
		log.Debugf("config gen: wrote %s (wisp set=%v dmsg_web set=%v skynet_web set=%v)", confPath, conf.Wisp != nil, conf.DmsgWeb != nil, conf.SkynetWeb != nil)
		if back, rerr := os.ReadFile(confPath); rerr != nil { //nolint:gosec
			log.WithError(rerr).Debug("config gen: read-back of the written config failed")
		} else {
			log.Debugf("config gen: read-back %s: %d bytes written, %d bytes read, wisp in written=%v, wisp in read=%v", confPath, len(jsonData), len(back), strings.Contains(string(jsonData), `"wisp"`), strings.Contains(string(back), `"wisp"`))
		}
	}
	// Print results.
	j, err := json.MarshalIndent(conf, "", "\t")
	if err != nil {
		log.WithError(err).Fatal("Failed to marshal config to indented JSON")
	}
	if filter := serviceProjectionJQ(); filter != "" {
		j, err = script.Echo(string(j)).JQ(filter).Bytes()
		if err != nil {
			log.Fatalf("Failed to convert config to service config format: %v", err)
		}
		var data any
		if err = json.Unmarshal(j, &data); err != nil {
			log.Fatalf("Failed to convert config to service config format: %v", err)
		}
		j, err = json.MarshalIndent(data, "", "    ")
		if err != nil {
			log.WithError(err).Fatal("Failed to marshal config to indented JSON")
		}
	}
	//print config to stdout, omit logging messages, exit
	if stdout {
		if squash {
			cmdutil.Print(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(string(j), " ", ""), "\n", ""), "\t", "")) //nolint:errcheck,gosec
			return
		}
		cmdutil.Print(string(j)) //nolint:errcheck,gosec
		return
	}
	//hide the printing of the config to the terminal
	if hide {
		log.Infof("Updated file '%s'\n", output)
		return
	}
	//default behavior
	log.Infof("Updated file '%s' to:\n%s\n", output, j)
}

func getInterfaceNames() string { //nolint Note: pending implementation for config gen
	// This runs at flag registration, on every invocation. netutil, not net,
	// because Android denies net.Interfaces the netlink dump it needs.
	interfaces, err := netutil.Interfaces()
	if err != nil {
		cmdutil.Println("Error:", err)
		return ""
	}

	var interfaceNames []string
	defaultInterface := ""
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		if netutil.IsVirtualInterface(iface.Name) {
			continue
		}
		interfaceNames = append(interfaceNames, iface.Name)
		if iface.Index == 0 && defaultInterface == "" {
			defaultInterface = iface.Name
		}
	}

	if defaultInterface != "" {
		// Move the default interface name to the beginning of the list
		for i, name := range interfaceNames {
			if name == defaultInterface {
				copy(interfaceNames[1:i+1], interfaceNames[:i])
				interfaceNames[0] = defaultInterface
				break
			}
		}
	}

	return strings.Join(interfaceNames, ", ")
}

// Which SKYENV variable each `config gen` flag controls. applyFlagsToConf
// uses them to uncomment the matching template line; FlagArgsForSkyenv walks
// them the other way, from a variable to the flag that sets it.
var (
	// Boolean flags: the line the flag turns on.
	flagToEnv = map[string]string{
		"pkg":                       "PKGENV=true",
		"ishv":                      "ISHYPERVISOR=true",
		"dmsghttp":                  "DMSGHTTP=true",
		"public":                    "VISORISPUBLIC=true",
		"servevpn":                  "VPNSERVER=true",
		"serveproxy":                "PROXYSERVER=true",
		"servechat":                 "SKYCHAT=true",
		"autoconn":                  "DISABLEPUBLICAUTOCONN=true",
		"publicip":                  "DISPLAYNODEIP=true",
		"no-direct-transports":      "NODIRECTTRANSPORTS=true",
		"no-dmsg-server-transports": "NODMSGSERVERTRANSPORTS=true",
		"pty-rpc-exec":              "PTYRPCEXEC=true",
		// The resolving proxies. Missing from this map, `config gen --dmsgweb`
		// left DMSGWEB commented in the conf it emitted, so a later run from
		// that conf produced a config with no dmsg_web block at all. The proxy
		// chain was silently off; found live with nothing on 4445 or 4446.
		"dmsgweb":         "DMSGWEB=true",
		"skynetweb":       "SKYNETWEB=true",
		"skydns":          "SKYDNS=true",
		"no-wallet":       "NOWALLET=true",
		"cascade":         "CASCADE=true",
		"external-apps":   "EXTERNALAPPS=true",
		"flight-recorder": "FLIGHTRECORDER=true",
		"mux-fec":         "MUXFEC=true",
		"hv-ui-disable":   "HVUIDISABLE=true",
		"pty-persist":     "PTYPERSIST=true",
		"no-dmsgscp":      "NODMSGSCP=true",
		"no-stats":        "NOSTATS=true",
	}
	// String flags: KEY='value' lines.
	valueFlagToEnv = map[string]string{
		"cliaddr":     "CLIADDR",
		"loglvl":      "LOGLVL",
		"hvaddr":      "HVHTTPADDR",
		"timeout":     "SHUTDOWNTIMEOUT",
		"rewardaddr":  "REWARDSKYADDR",
		"alert-email": "ALERTEMAIL",
		// The resolvers' string knobs, for the same reason as the two bools
		// above: an upstream or a bind address that cannot round-trip is a
		// chain that comes back up pointing somewhere else, or nowhere.
		"dmsgweb-upstream":      "DMSGWEBUPSTREAM",
		"skynetweb-upstream":    "SKYNETWEBUPSTREAM",
		"dmsgweb-addr":          "DMSGWEBADDR",
		"skynetweb-addr":        "SKYNETWEBADDR",
		"dmsgweb-sk":            "DMSGWEBSK",
		"resolver-ca":           "RESOLVERCA",
		"wallet-custody":        "WALLETCUSTODY",
		"wallet-dir":            "WALLETDIR",
		"wallet-remote":         "WALLETREMOTE",
		"disableapps":           "DISABLEAPPS",
		"wisp-socks":            "WISPSOCKS",
		"log-hook-level":        "LOGHOOKLEVEL",
		"log-server-addr":       "LOGSERVERADDR",
		"pty-ssh-listen":        "PTYSSHLISTEN",
		"dmsgscp-root":          "DMSGSCPROOT",
		"memory-limit":          "MEMORYLIMIT",
		"autoconn-max-per-type": "AUTOCONNMAXPERTYPE",
	}
	// Integer/port flags: bare KEY=N lines (e.g. #TRANSPORTPORT=0).
	intFlagToEnv = map[string]string{
		"transport-port":      "TRANSPORTPORT",
		"stcpr":               "STCPRPORT",
		"sudph":               "SUDPHPORT",
		"min-hops":            "MINHOPS",
		"ar-transport-limit":  "ARTRANSPORTLIMIT",
		"stats-retention":     "STATSRETENTION",
		"autoconn-max-total":  "AUTOCONNMAXTOTAL",
		"autoconn-site-links": "AUTOCONNSITELINKS",
	}
	// Array-shaped flags: bash-array lines KEY=('a' 'b' 'c'), taken
	// comma-separated on the CLI (`--hvpks PK1,PK2`) — split, trimmed, empties
	// dropped, single-quoted. Mirrors how SkyenvArray decodes them: round-trip
	// safe.
	arrayFlagToEnv = map[string]string{
		"hvpks":           "HYPERVISORPKS",
		"dmsgpty":         "DMSGPTYPKS",
		"survey":          "SURVEYPKS",
		"url":             "SVCCONFADDR",
		"tpsetup":         "TPSETUPPKS",
		"routesetup":      "ROUTESETUPPKS",
		"vpnwl":           "VPNSERVERWL",
		"proxywl":         "PROXYSERVERWL",
		"skycoinwebnodes": "SKYCOINWEBNODES",
		"stun":            "STUNSERVERS",
		"dmsg-servers":    "DMSGSERVERS",
		"ws-peer":         "WSPEERS",
	}
)

// FlagArgsForSkyenv returns the `config gen` arguments that set what the
// SKYENV line key=value would — value in the plain form autoconfig holds
// before it quotes it for the file: "true"/"false", a string, a number, or a
// comma-separated list. ok is false when no flag controls key.
//
// It exists for a caller that has just EDITED the SKYENV file and re-enters
// `config gen` in the same process (the browser build has no subprocess):
// gen reads the file into its flag DEFAULTS at init, so an edit made after
// that is invisible to it unless passed explicitly. A subprocess would have
// re-read the file; passing the flags gives both paths the same result.
func FlagArgsForSkyenv(key, value string) (args []string, ok bool) {
	for flag, line := range flagToEnv {
		if k, _, _ := strings.Cut(line, "="); k == key {
			return []string{"--" + flag + "=" + value}, true
		}
	}
	for _, m := range []map[string]string{valueFlagToEnv, intFlagToEnv, arrayFlagToEnv} {
		for flag, k := range m {
			if k == key {
				return []string{"--" + flag, value}, true
			}
		}
	}
	return nil, false
}

// applyFlagsToConf uncomments settings in the conf template that correspond
// to flags passed on the command line. This makes -q/-Q output reflect the
// user's intent (e.g., `config gen -iq` uncomments ISHYPERVISOR=true).
func applyFlagsToConf(conf string, cmd *cobra.Command) string {
	lines := strings.Split(conf, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		// Check boolean flags
		for flagName, envSetting := range flagToEnv {
			// The template shows some of these as false, so only the key is matched.
			key := strings.TrimSuffix(envSetting, "true")
			if cmd.Flags().Changed(flagName) && strings.HasPrefix(trimmed, "#"+key) {
				lines[i] = key + cmd.Flags().Lookup(flagName).Value.String()
			}
		}
		// Check value flags
		for flagName, envKey := range valueFlagToEnv {
			if cmd.Flags().Changed(flagName) {
				val, _ := cmd.Flags().GetString(flagName) //nolint:errcheck
				if val != "" && strings.Contains(trimmed, envKey) && strings.HasPrefix(trimmed, "#") {
					lines[i] = envKey + "='" + val + "'"
				}
			}
		}
		// Check integer/port flags (bare KEY=N lines, e.g. #TRANSPORTPORT=0)
		for flagName, envKey := range intFlagToEnv {
			if !cmd.Flags().Changed(flagName) {
				continue
			}
			val := flagDigits(cmd, flagName)
			// Match the bash (#KEY=) or PowerShell (#$KEY=) template form.
			if strings.HasPrefix(trimmed, "#"+envKey+"=") {
				lines[i] = envKey + "=" + val
			} else if strings.HasPrefix(trimmed, "#$"+envKey+"=") {
				lines[i] = "$" + envKey + "=" + val
			}
		}
		// Check array flags (bash-array form: KEY=('a' 'b' 'c'))
		for flagName, envKey := range arrayFlagToEnv {
			if !cmd.Flags().Changed(flagName) {
				continue
			}
			val, _ := cmd.Flags().GetString(flagName) //nolint:errcheck
			if val == "" {
				continue
			}
			// Match either the empty template form (#KEY=('')) or a
			// previously-set non-empty form (#KEY=('foo')) so re-runs
			// of -q with new flag values overwrite the prior line.
			commentedKey := "#" + envKey + "="
			if !strings.HasPrefix(trimmed, commentedKey) {
				continue
			}
			parts := strings.Split(val, ",")
			out := make([]string, 0, len(parts))
			for _, p := range parts {
				p = strings.TrimSpace(p)
				if p == "" {
					continue
				}
				out = append(out, "'"+p+"'")
			}
			if len(out) == 0 {
				continue
			}
			lines[i] = envKey + "=(" + strings.Join(out, " ") + ")"
		}
	}
	return strings.Join(lines, "\n")
}

// applyHVAuthEnv puts a declared HVAUTH into the hypervisor section.
func applyHVAuthEnv(log *logging.Logger) {
	hvAuthEnv := scriptExecString("${HVAUTH}")
	if v, ok := hvAuthFromEnv(hvAuthEnv); ok {
		conf.Hypervisor.EnableAuth = v
	} else if strings.TrimSpace(hvAuthEnv) != "" {
		log.Warnf("ignoring HVAUTH=%q in skywire.conf: want true or false", hvAuthEnv)
	}
}

// hvAuthFromEnv interprets the HVAUTH value from skywire.conf. ok is
// false when HVAUTH is unset or is not a recognized boolean — the
// caller leaves the gate untouched in both cases, and warns in the
// second. Anything other than these spellings is a typo in the conf
// rather than an instruction, and silently picking a side there would
// either expose an unauthenticated UI or lock an operator out.
func hvAuthFromEnv(s string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes":
		return true, true
	case "false", "0", "no":
		return false, true
	default:
		return false, false
	}
}

// flagDigits reads an integer-shaped flag as the digits it was set to.
//
// GetInt is typed and fails on a flag declared as any other integer kind —
// a uint, say — returning 0 with the error dropped, so the conf got
// KEY=0 no matter what the operator passed. A flag's own string value is
// already the number, whatever width or signedness it was declared with.
func flagDigits(cmd *cobra.Command, name string) string {
	if f := cmd.Flags().Lookup(name); f != nil {
		return f.Value.String()
	}
	return "0"
}

// setFlag returns args with flag set to val, replacing "flag val" or
// "flag=val" where present and appending otherwise.
func setFlag(args []string, flag, val string) []string {
	out := append([]string(nil), args...)
	for i, a := range out {
		switch {
		case a == flag && i+1 < len(out):
			out[i+1] = val
			return out
		case strings.HasPrefix(a, flag+"="):
			out[i] = flag + "=" + val
			return out
		}
	}
	return append(out, flag, val)
}

// skyDNSDefault turns skydns on where it only takes the mesh zones: Linux with
// systemd-resolved, and a config made as root, as the packages run the visor.
// Elsewhere it would rewrite /etc/resolv.conf, so SKYDNS=true opts in there.
func skyDNSDefault() bool {
	return runtime.GOOS == "linux" && os.Geteuid() == 0 && vpn.SkyDNSSplitDNS()
}

// skydnsArgs gives skydns the resolver CA when one is configured, so HTTPS to
// mesh names works through it as it does through the resolving proxies.
func skydnsArgs(base []string) []string {
	if resolverCA == "" {
		return base
	}
	return setFlag(base, "--ca", resolverCA)
}

// unknownKeysCarry adds the keys of the config being regenerated that this
// build has no field for, so a newer setting survives `config gen -r`.
func unknownKeysCarry(log *logging.Logger, jsonData []byte) []byte {
	prior, err := os.ReadFile(confPath) //nolint:gosec // the config being regenerated
	if err != nil {
		return jsonData
	}
	merged, err := visorconfig.UnknownKeysCarry(prior, jsonData)
	if err != nil {
		log.WithError(err).Warn("Could not keep the unrecognized keys of the old config")
		return jsonData
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, merged, "", "  "); err != nil {
		return jsonData
	}
	return indented.Bytes()
}

// keepPtyKeyAccess carries over on a regen the per-key pty limits set with
// "config set pty.key_access". No skywire.conf variable holds them.
func keepPtyKeyAccess() {
	if !regenerate || oldConfCache == nil || oldConfCache.Pty == nil || conf.Pty == nil {
		return
	}
	conf.Pty.KeyAccess = oldConfCache.Pty.KeyAccess
}
