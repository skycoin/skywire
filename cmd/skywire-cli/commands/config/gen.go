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

// Default file and app names
const (
	dmsghttpConfigName = "dmsghttp-config.json"
	// the same contents as conf.skywire.skycoin.com or the embedded fallback
	servicesConfigName = "services-config.json"
	exampleServerName  = "example-server-app"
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
	// Deployment services are dmsg-only. --dmsghttp is the default, kept as a hidden no-op.
	skyenvBoolVarP(genConfigCmd.Flags(), &dmsgHTTP, "dmsghttp", "d", "${DMSGHTTP:-false}", "use only dmsg for skywire services, no http (this is the default)")
	gHiddenFlags = append(gHiddenFlags, "dmsghttp")
	skyenvStringVarP(genConfigCmd.Flags(), &dmsgHTTPPath, "dmsgconf", "D", "${DMSGCONF}", "dmsghttp config path")
	gHiddenFlags = append(gHiddenFlags, "dmsgconf")
	// For China-only fallback behavior set DMSGHTTP=true and DISABLEPUBLICAUTOCONN=true.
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
	// One port for every transport type (stcpr and WS on tcp, the rest on udp), so a public
	// visor needs one firewall rule. Per-type ports above override it.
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

	// Browsers use the dmsgweb SOCKS5 port for .dmsg and .skynet. With both enabled, dmsgweb's
	// upstream is chained to skynetweb.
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
	// Extra resolving proxies, each with its own port, bind address and, for dmsg, identity.
	skyenvArrayVar(genConfigCmd.Flags(), &extraResolvers, "resolvers", "${RESOLVERS[@]}", "additional resolving proxies; CSV of <kind>:<port>[;name=|addr=|suffix=|sk=|upstream=|chain=|alias=]")
	gHiddenFlags = append(gHiddenFlags, "resolvers")

	// The loopback browse proxy also serves HTTPS status-<surface>.<suffix> pages when a real
	// wildcard cert for *.<suffix> is given. It is on by default.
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
	// Visible because it takes away the local UI on --chataddr, so operators must find it.
	skyenvBoolVar(genConfigCmd.Flags(), &skychatPortless, "chatportless", "${SKYCHATPORTLESS:-false}", "run skychat with no TCP port; reach its UI only through the hypervisor")

	// Skycoin apps are off by default. SKYCOINWEBUSER is security critical, as the wallet uses
	// ~/.skycoin/wallets and should run as the operator when the visor is _skywire.
	skyenvBoolVar(genConfigCmd.Flags(), &skycoinDaemonEnable, "skycoind", "${SKYCOIND:-false}", "autostart skycoin daemon (legacy single instance)")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinDaemonFiber, "skycoindfiber", "${SKYCOIND_FIBER_TOML}", "legacy FIBER_TOML path (single instance)")
	gHiddenFlags = append(gHiddenFlags, "skycoindfiber")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinDaemonAPISets, "skycoindapi", "${SKYCOIND_API_SETS}", "legacy api sets (single instance)")
	gHiddenFlags = append(gHiddenFlags, "skycoindapi")
	skyenvStringVar(genConfigCmd.Flags(), &skycoinDaemonUser, "skycoindUSER", "${SKYCOIND_USER}", "skycoin daemon UID (applies to every instance)")
	gHiddenFlags = append(gHiddenFlags, "skycoindUSER")
	// Each SKYCOIND_INSTANCES entry is "skycoin" or a fiber.toml path, and gets its own app with
	// an allocated --port (base 6420, step 2) and --data-dir.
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
	// 8002 because skychat already uses the shared upstream default, 127.0.0.1:8001.
	skyenvStringVar(genConfigCmd.Flags(), &skycoinWebAddr, "skycoinwebaddr", "${SKYCOINWEBADDR:-"+swAddr+"}", "skycoin web bind address (host:port), or "+skycoinWebNoPort+" for no port")
	gHiddenFlags = append(gHiddenFlags, "skycoinwebaddr")
	// The bash array arrives as CSV, which is later split into repeated --node-url flags.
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

	// The embedded DMSG server is always on for a hypervisor. To run without it, remove
	// hypervisor.lan_dmsg_server.enable from the config by hand.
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
		// Flag defaults were read at registration, maybe from another env file (js autoconfig
		// re-runs config gen in process), so set the path here before any flag is read.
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
		// `output` is shared with `config update`, whose later registration resets it to "", so
		// resolve ${OUTPUT} here, where we know whether -o was passed.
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
		// Under js the resolving proxies and proxy client are the page's clearnet path, so they are
		// on by default. Explicit flags still win.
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
			// A browser visor is not dmsg-reachable, so the setup node cannot dial it back. Cascade
			// route setup is therefore the default under js, and --cascade=false still wins.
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
					// With -p, root writing into a dir owned by 'skywire' is expected, so do not warn.
					if (owner != rootOwner) && root && !pkgEnv {
						log.Warnf("writing config as root to %s (owned by %q, not root); pass -p for the package path or -o to choose explicitly", confPath, owner)
					}
					if !root && (owner == rootOwner) {
						log.Fatal("Insufficient permissions to write to the specified path")
					}
				}
			}
		}
		if pkgEnv && configServicePath == servicesConfigName {
			configServicePath = skyenv.SkywirePath + "/" + servicesConfigName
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

// fetchServiceConfig gets service endpoints over DMSG using embedded servers, then plain
// HTTP from the config service, then the embedded deployment.ServicesJSON.
func fetchServiceConfig(log *logging.Logger) {
	var err error
	// A host held to its own dmsg servers must not reach the public ones here.
	if !noFetch && !dmsgHTTP && onlyDmsgServers == "" {
		// Try DMSG-first fetch if we have a config service DMSG address
		if fetchServiceConfigDmsg(log) {
			return
		}
		// A dmsg:// conf URL has no plain HTTP form, so go straight to the embedded config.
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

	// An explicit dmsg:// --url overrides the embedded conf service address.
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

	// Use a discard logger in stdout mode so DMSG logs do not pollute the JSON output.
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

	// The conf service is not in dmsg discovery, so seed its entry with every embedded server as
	// a relay to avoid loud "entry is not found" errors, as pkg/visor/init_dmsg.go does.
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

	// FallbackRoundTripper tries each connected DMSG server directly, since the conf service is
	// not registered in discovery.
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

// resolveGenOutput picks the path `config gen` writes. A command line -o wins, then
// ${OUTPUT} from skyenv, then current, which the -p/-u default resolves later.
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
				// --sk or SK in skywire.conf wins over the old config's key, since autoconfig regenerates on
				// every run. Unset keeps the existing identity.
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

// mergeExistingApps keeps a regen from dropping custom apps or resetting per-app settings
// (#6184). Binary and Port always come from the new defaults, and new default apps appear.
func mergeExistingApps(log *logging.Logger) {
	if !regenerate || oldConfCache == nil {
		return
	}
	// The visor writes app_settings and config gen cannot rebuild it, so carry it over.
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
		if prev.RoutingPolicy != "" {
			conf.Launcher.Apps[i].RoutingPolicy = prev.RoutingPolicy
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

// noServerAppsOn turns off vpn-server and skysocks autostart on js, where a tab cannot serve
// them. It must run after mergeExistingApps, which would restore the autostart.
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

// configureDMSGHTTP loads the dmsghttp server list when dmsg URLs are needed. The separate
// dmsghttp-config.json path is kept for compatibility and custom overrides.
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
				log.WithError(err).Fatal("Failed to unmarshal " + dmsghttpConfigName)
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

// serviceProjectionJQ returns the JQ filter that reshapes the visor config into a service's
// config, or "" if no flag is set. The first set wins, in order sn, dmsgsrv, disc.
func serviceProjectionJQ() string {
	switch {
	case snConfig:
		return "{public_key: .pk, secret_key: .sk, dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}, transport_discovery: (.transport.discovery_dmsg // .transport.discovery), log_level: .log_level}"
	case dmsgSrvConfig:
		// The dmsg-server `dmsg` block has the visor's shape, and public_address is top level. For
		// several deployments the operator edits `dmsg` into an array by hand.
		return "{public_key: .pk, secret_key: .sk, dmsg: {discovery: .dmsg.discovery, discovery_dmsg: .dmsg.discovery_dmsg, sessions_count: .dmsg.sessions_count, servers: .dmsg.servers}, public_address: \"\", local_address: \":8081\", health_endpoint_address: \":8082\", log_level: .log_level, max_sessions: 2048}"
	case dmsgDiscConfig:
		// Keys map to Config in cmd/dmsg/dmsg-discovery/commands/config.go. dmsg_servers is the
		// static transit set.
		return "{public_key: .pk, secret_key: .sk, addr: \":9090\", redis: \"redis://localhost:6379\", dmsg_port: 80, mode: \"dual\", dmsg_servers: .dmsg.servers, log_level: .log_level}"
	case tpdConfig:
		// The `dmsg` block has the same shape as in the other services, so operators see one schema.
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
		// Default routing policy is "none" (one route, no mux) because the adaptive preset is not
		// yet reliable under load. An explicit skywire.conf value wins.
		PolicyPerDial: "none",
		// Cascade route setup is opt-in (--cascade) on native builds until enough of the network
		// runs its handler (#3843). It is on by default under js.
		EnableCascadeRouteSetup: cascadeRouteSetup,
	}

	if policyPerDial != "" {
		conf.Routing.PolicyPerDial = policyPerDial
	} else {
		// With no explicit policy use "none", since the adaptive preset is still unsteady under
		// load.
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
		// The visor writes these maps from `cli route settings`, so a regen must keep them. A fresh
		// generate must never inherit them.
		if regenerate && len(oldConfCache.Routing.RouterSettings) > 0 {
			conf.Routing.RouterSettings = oldConfCache.Routing.RouterSettings
		}
		if regenerate && len(oldConfCache.Routing.RouterAppSettings) > 0 {
			conf.Routing.RouterAppSettings = oldConfCache.Routing.RouterAppSettings
		}
		// The visor writes transport_preference from `cli tp preference`, so a regen must keep it.
		if regenerate && len(oldConfCache.Routing.TransportPreference) > 0 {
			conf.Routing.TransportPreference = oldConfCache.Routing.TransportPreference
		}
		// Routing policy is deliberately not kept from the old JSON. POLICYPERDIAL in skywire.conf
		// is the only source of truth, so an old default does not stay pinned.
	}
}

// configureLauncher sets up the app launcher, dmsgpty, STCP, UI server, log server and other
// base fields, and applies dmsghttp overrides if enabled.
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

	// Deployment services are dmsg-only, so the dmsg:// URLs from services-config.json's *_dmsg
	// fields go straight into the primary fields.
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

	// DMSGSERVERCONF folds a standalone dmsg server into this visor. It keeps its own key and
	// ports.
	if dmsgServerConf != "" {
		conf.Dmsg.Server = &dmsgc.DmsgServerConfig{Enabled: true, ConfigPath: dmsgServerConf}
	} else if dmsgServerOwnKey {
		// DMSGSERVER runs the server on the visor key. An empty LocalAddress shares the transport
		// port, so TRANSPORTPORT should be pinned to a reachable port.
		conf.Dmsg.Server = &dmsgc.DmsgServerConfig{
			Enabled:       true,
			PublicAddress: dmsgServerPublicAddr,
			WSTLSAddress:  dmsgServerWSTLSAddr,
		}
		if deploymentHost != "" {
			conf.Dmsg.Server.WSSDomainSuffix = strings.TrimPrefix(deploymentWSSSuffix, ".")
		}
	}

	// The relay's unix socket is 0600 for the visor's user, so DMSGRELAYADDR gives services of
	// other users a loopback TCP acceptor gated by a key allowlist.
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

	// Emit a wallet block only if asked, so today's defaults are not frozen into the file.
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

// wsPeers is --ws-peer, "<pk>@<ws(s)://…>", a WebSocket peer at a known address that is
// never published, such as a hypervisor reached at its own origin by the desk it serves.
var wsPeers string

// keepPersistentTransports carries over on a regen the transports set from the dashboard or
// "config set" and the pty fs mounts. WebSocket ones come from WSPEERS and are not kept.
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

// keepUserKeys carries the operator's survey, route setup and transport setup keys over a
// regen. They have no skywire.conf variable.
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

// configureWSPeers pins each --ws-peer in transport.ws_table, read before the address
// resolver, and makes it a persistent transport that is opened at boot and re-dialed.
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
	// Always include the hypervisor config so it can be enabled at runtime. Enable is autostart.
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
		// A hypervisor gets the embedded DMSG server. It has no config gen flag to turn it off.
		if hypervisor {
			// Generate the LAN DMSG keypair now, since omitempty keeps a zero key array and reading an
			// all-zero sk back fails with ErrInvalidSecKey.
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

// buildCoinNodes parses --coin-nodes entries "<local_addr>[@<dmsg_port>]", with the dmsg
// port defaulting to local_addr's port. A whitelist must be added in the config by hand.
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

// buildSkycoinDaemonApps emits one app per SKYCOIND_INSTANCES entry, else one legacy daemon.
// With instances, SKYCOIND_FLAGS must not set --port or --data-dir.
func buildSkycoinDaemonApps() ([]appserver.AppConfig, error) {
	insts := splitCSV(skycoinDaemonInstances)

	if len(insts) == 0 {
		// Emit the single daemon even if SKYCOIND is off so the Apps tab can enable it. Port and
		// data-dir are left to skycoin's defaults (6420 and ~/.skycoin).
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

		// --port and --data-dir must differ per instance. SKYCOIND_FLAGS layers on the defaults.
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

		// Step the app port by 1 from SkycoinDaemonPort so each instance has its own.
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

// parseDaemonInstance maps an entry to a name and fiber.toml path. "skycoin" means built-in
// defaults, and anything else is a path named by its basename without .toml.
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

// splitDaemonFlags tokenizes SKYCOIND_FLAGS like a shell, keeping quoted values intact.
func splitDaemonFlags(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	return visorconfig.SplitArgs(s)
}

// skychatExternalArgs builds the Args for skychat in external-apps mode. pair adds
// --pair-enable, which group chat needs to propagate messages (#2580, #2585).
func skychatExternalArgs(addr string, pair bool) []string {
	args := []string{"app", "skychat", "--addr", addr}
	if pair {
		args = append(args, "--pair-enable")
	}
	return args
}

// skychatInternalArgs builds the Args for internal skychat, without the "app skychat" prefix
// but with the same --addr. portless drops the listener, leaving hypervisor-only access.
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

// skycoinWebFlags builds the flags for external and internal skycoin-web. An external
// process keeps a port even if SKYCOINWEBADDR says none, as the hypervisor cannot serve it.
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
		// With no SKYCOINWEBNODES and a resolving proxy on, default to the deployment's skycoin node
		// over the mesh, as in services-config.json prod.skycoin_node_dmsg.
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
				// --pair-enable opens pair-RPC to the visor, which group chat and `cli skychat group
				// history` need (#2580, #2585). SKYCHATPAIR sets it, on by default.
				Args: skychatExternalArgs(chatAddr, skychatPairEnable),
			},
			{
				// Restart on failure, or a crashed skysocks server stays advertised in SD while every client
				// times out on it. A clean operator stop is still respected.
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
				// LAN/WiFi gateway that NATs clients into the vpn-client tunnel. Off by default, enabled by
				// --servevpnrouter (VPNROUTER), and needs --vpnrouter-lan-ifc.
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
				// --market-port uses the market app's port constant, so the client dials where it listens.
				Args: []string{"app", "skydex-client", "--addr", skyenv.SkydexClientAddr, "--market-port", strconv.Itoa(int(skyenv.SkydexMarketPort))},
			},
		}
		// Skycoin full node, as one entry or one per SKYCOIND_INSTANCES entry with its own --port,
		// --data-dir and FIBER_TOML.
		daemons, derr := buildSkycoinDaemonApps()
		if derr != nil {
			log.WithError(derr).Fatal("invalid skycoin daemon configuration")
		}
		apps = append(apps, daemons...)

		// Opt-in external wallet (`skywire app skycoin web`). User drops to the operator's UID so
		// the wallet dir is writable when the visor runs as _skywire.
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
				// --pair-enable and --addr match the external-apps branch, so both modes behave the same.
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
				// LAN/WiFi gateway that NATs clients into the vpn-client tunnel. Off by default, enabled by
				// --servevpnrouter (VPNROUTER) with --vpnrouter-lan-ifc.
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
				// Default internal wallet. User= does nothing here, so on a root visor a wallet dir lands
				// under /root. Only external mode can drop to SKYCOINWEBUSER.
				Name:      skyenv.SkycoinWebName,
				AutoStart: skycoinWebEnable,
				Port:      routing.Port(skyenv.SkycoinWebPort),
				Args:      swFlags,
				User:      skycoinWebUser,
			},
		}
	}

	// Fibercoin node discovery (ServiceTypeCoin). The node runs on its own and the visor only
	// forwards and advertises it (pkg/visor/init_coinnode.go).
	coinNodeCfgs, cnErr := buildCoinNodes()
	if cnErr != nil {
		log.WithError(cnErr).Fatal("invalid coin-nodes configuration")
	}
	conf.CoinNodes = coinNodeCfgs

	// Merge the old apps so a regen keeps custom apps and toggles. This runs before
	// --disable-apps so an explicit disable still wins.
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
				Name:      exampleServerName,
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
				// An autostarted proxy client reconnects in process instead of restarting on total collapse.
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
		// On first run the UI password gate is on unless --disable-auth. Not under js, where no
		// users.db survives a reload and every load would demand a new password.
		if !regenerate && !disableAuth && skyenv.OS != "js" {
			conf.Hypervisor.EnableAuth = true
		}
		// A regen keeps the old gate, or every autoconfig would reset an operator's --noauth.
		if regenerate && !disableAuth && !enableAuth && oldConfCache != nil && oldConfCache.Hypervisor != nil {
			conf.Hypervisor.EnableAuth = oldConfCache.Hypervisor.EnableAuth
		}
		// HVAUTH in skywire.conf outranks the value kept on regen. --auth and --noauth still win.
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

// configureResolvingProxies fills dmsg_web and skynet_web for --dmsgweb and --skynetweb.
// With both on, dmsgweb chains to skynetweb so port 4445 covers .dmsg and .skynet.
func configureResolvingProxies(log *logging.Logger) {
	if enableDmsgWeb {
		conf.DmsgWeb = &visorconfig.DmsgWebConfig{
			Enable:        true,
			UpstreamSOCKS: dmsgWebUpstreamSOCKS,
			ProxyAddr:     dmsgWebProxyAddr,
		}
		// A key the deployment knows, such as for the survey whitelist, cannot rotate, so the
		// resolver answers under it in process without a second full dmsg client.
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

// configureExtraResolvers parses --resolvers and validates the whole resolver set, so a port
// conflict is reported when the config is made and not only in a visor log.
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

// configureBrowseOrigin enables the loopback browse proxy (pkg/visor/meshproxy.go). TLS
// needs --browse-tls-cert and key, else it is plain HTTP, never self-signed.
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

// Which SKYENV variable each `config gen` flag controls, used by applyFlagsToConf and in
// reverse by FlagArgsForSkyenv.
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
		// A flag missing here stays commented in the emitted conf, and a later run drops it.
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
		// The resolver strings must round-trip too, or the proxy chain comes back pointing
		// elsewhere.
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
	// Comma-separated array flags become bash arrays KEY=('a' 'b'), split, trimmed, without
	// empties and single-quoted, to mirror how SkyenvArray decodes them.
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

// FlagArgsForSkyenv returns the `config gen` args for SKYENV key=value, or ok false. Callers
// that edit the file and re-enter gen in process need it, as defaults were read at init.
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

// applyFlagsToConf uncomments the conf template lines for flags passed on the command line,
// so -q/-Q output reflects them.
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
			// Match the empty form and a previously set one, so a rerun of -q overwrites the line.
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

// hvAuthFromEnv parses HVAUTH. ok is false if unset or not a known boolean, and the gate is
// then left alone, since guessing could expose the UI or lock the operator out.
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

// flagDigits reads an integer flag's string value. GetInt fails on other integer kinds such
// as uint, which would write KEY=0.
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

// skyDNSDefault turns skydns on for a root-made config on Linux with systemd-resolved, where
// it only takes the mesh zones. Elsewhere it rewrites /etc/resolv.conf, so opt in.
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
