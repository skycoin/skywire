// Package cliconfig cmd/skywire-cli/commands/config/root.go c4-vis-cli
package cliconfig

import (
	"strconv"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var logger = logging.MustGetLogger("skywire-cli")

var (
	conf                = new(visorconfig.V1)
	dmsgHTTPServersList = &visorconfig.DmsgHTTPServers{
		Prod: visorconfig.DmsgHTTPServersData{DMSGServers: []*disc.Entry{}},
	}
	path                       string
	noFetch                    bool
	stcprPort                  int
	sudphPort                  int
	transportPort              int
	genMinHops                 int
	arTransportLimit           int
	noDirectTransports         bool
	noDmsgServerTransports     bool
	ptyRPCExec                 bool
	sk                         cipher.SecKey
	output                     string
	confPath                   string
	configName                 string //nolint Note: configName used, but golangci-lint marked it unused in wrong
	stdout                     bool
	squash                     bool
	regenerate                 bool
	retainHypervisors          bool
	pText                      string
	pkgEnv                     bool
	usrEnv                     bool
	hypervisor                 bool
	hvDeskAddr                 string
	hypervisorPKs              string
	dmsgptyWlPKs               string
	surveyWhitelistPKs         string
	routeSetupNodes            string
	transportSetupPKs          string
	dmsgHTTP                   bool
	minDmsgSess                int
	vpnServerEnable            bool
	vpnRouterEnable            bool
	vpnRouterLanIfc            string
	vpnRouterSubnet            string
	vpnRouterWifi              bool
	vpnRouterSSID              string
	vpnRouterPassphrase        string
	vpnRouterBand              string
	vpnRouterChannel           int
	vpnRouterCountry           string
	vpnRouterOpenWiFi          bool
	vpnRouterMeshGW            bool
	vpnRouterMeshGWCIDR        string
	vpnRouterMeshTLS           bool
	disableAuth                bool
	enableAuth                 bool
	enablePKEndpoint           bool
	selectedOS                 string
	disableApps                string
	serviceConfURL             = deployment.ProdConf.Conf
	dnsServer                  = "1.1.1.1"
	services                   visorconfig.Services
	servicesConfig             servicesConf
	force                      bool
	hide                       bool
	walletCustody              string
	walletDir                  string
	walletRemotePK             string
	noWallet                   bool
	all                        bool
	outUnset                   bool
	ver                        string
	root                       = visorconfig.RunningAsRoot()
	gHiddenFlags               []string
	uHiddenFlags               []string
	binPath                    string
	logLevel                   string
	pkg                        bool
	input                      string
	updateEndpoints            bool
	addHypervisorPKs           string
	resetHypervisor            bool
	setVPNClientKillswitch     string
	addVPNClientSrv            string
	resetVPNclient             bool
	addVPNServerWhitelist      string
	setVPNServerSecure         string
	setVPNServerAutostart      string
	setVPNServerNetIfc         string
	resetVPNServer             bool
	addSkysocksClientSrv       string
	resetSkysocksClient        bool
	skysocksWhitelist          string
	resetSkysocks              bool
	setPublicAutoconnect       string
	minHops                    int
	cascadeRouteSetup          bool
	policyPerDial              string
	usr                        bool
	public                     bool
	disablePublicAutoConn      bool
	displayNodeIP              bool
	addExampleApps             bool
	enableProxyClientAutostart bool
	proxyServerEnable          bool
	proxyServerWhitelist       string
	enableDmsgWeb              bool
	enableSkynetWeb            bool
	wispUpstreamSOCKS          string
	enableSkymailBridge        bool
	dmsgWebUpstreamSOCKS       string
	skynetWebUpstreamSOCKS     string
	dmsgWebProxyAddr           string
	skynetWebProxyAddr         string
	extraResolvers             string
	noBrowseOrigin             bool
	browseOriginSuffix         string
	browseOriginTLSCert        string
	browseOriginTLSKey         string
	configServicePath          string
	dmsgHTTPPath               string
	snConfig                   bool
	dmsgDiscConfig             bool
	dmsgSrvConfig              bool
	tpdConfig                  bool
	sdConfig                   bool
	arConfig                   bool
	rfConfig                   bool
	externalApps               bool
	enableCalculateRoutes      bool
	logHookLevel               string
	logServerAddr              string
	ptySSHListen               string
	ptyPersist                 bool
	noDmsgscp                  bool
	dmsgscpRoot                string
	noStats                    bool
	statsRetention             int
	memoryLimit                string
	autoconnMaxTotal           int
	autoconnSiteLinks          int
	autoconnMaxPerType         string
	enableFlightRecorder       bool
	enableMuxFEC               bool
	hvUIDisable                bool
	skychatEnable              bool
	skychatAddr                string
	// skychatPairEnable adds --pair-enable to skychat, on by default (SKYCHATPAIR or
	// --servechatpair). Group chat needs it to propagate messages (#2580, #2585).
	skychatPairEnable bool
	// skychatPortless makes internal skychat bind no TCP port, reachable only through the
	// hypervisor (SKYCHATPORTLESS or --chatportless). It is ignored under --extapps.
	skychatPortless bool
	// Skycoin daemon and web wallet are off by default. An empty SkycoinWebUser runs the wallet
	// as the visor's own UID.
	skycoinDaemonEnable  bool
	skycoinDaemonFiber   string // legacy single-instance FIBER_TOML — superseded by skycoinDaemonInstances when that's non-empty
	skycoinDaemonAPISets string // legacy single-instance API sets — superseded by skycoinDaemonFlags when that's non-empty
	skycoinDaemonUser    string
	// skycoinDaemonInstances entries are "skycoin" or a fiber.toml path, each giving a
	// skycoin-daemon-<name> app with its own --web-interface-port and --data-dir.
	skycoinDaemonInstances string
	// skycoinDaemonFlags are appended to every instance. The ports and --data-dir differ per
	// instance, and gen errors if they appear here.
	skycoinDaemonFlags  string
	skycoinWebEnable    bool
	skycoinWebAddr      string
	skycoinWebNodeURLs  string // comma-separated; rendered as repeated --node-url flags
	skycoinWebWalletDir string
	skycoinWebElectrum  string // --btc-electrum-url; empty leaves skycoin-web on its built-in list
	skycoinWebUser      string
	// coinNodes is a CSV of "<local_addr>[@<dmsg_port>]" for running fibercoin nodes to
	// advertise (${COIN_NODES[@]}). It is independent of SKYCOIND.
	coinNodes                string
	rewardSkyAddr            string
	alertEmail               string
	hvHTTPAddr               string
	stunServers              string
	onlyDmsgServers          string
	shutdownTimeout          string
	publicVisorRegTimeout    string
	publicVisorMaxTransports int
	cliAddr                  string
	// lanDmsgPort and the optional public address configure the hypervisor's DMSG server. Pin
	// the port for WAN reachability, since 0 changes on every restart.
	lanDmsgPort          int
	lanDmsgPublicAddress string
	dmsgServerConf       string
	dmsgServerOwnKey     bool
	dmsgServerPublicAddr string
	dmsgServerWSTLSAddr  string
	dmsgRelayAddr        string
	dmsgRelayKeys        string
	dmsgWebSecretKey     string
	resolverCA           string
	skyDNSEnable         bool
	noDmsgRelay          bool
)

// RootCmd contains commands that interact with the config of local skywire-visor
var RootCmd = &cobra.Command{
	Use:   "config",
	Short: "Generate or update a skywire config",
	Long:  "Generate or update the config file used by skywire-visor.",
}

type servicesConf struct {
	Prod visorconfig.Services `json:"prod"`
}

// Thin wrappers around the shared skyenv helpers in cmdutil.
// These pass the package-level skyenvfile to the shared functions.

func scriptExecString(s string) string { return cmdutil.SkyenvString(s, skyenvfile) }
func scriptExecBool(s string) bool     { return cmdutil.SkyenvBool(s, skyenvfile) }
func scriptExecArray(s string) string  { return cmdutil.SkyenvArray(s, skyenvfile) }
func scriptExecInt(s string) int       { return cmdutil.SkyenvInt(s, skyenvfile) }
func parseDefault(s string) string     { return cmdutil.SkyenvDefault(s) } //nolint:unused

// vpnRouterArgs builds the vpn-router args from the config gen knobs, after prefix, which is
// nil for the internal app. Empty knobs are left to the app's defaults.
func vpnRouterArgs(prefix []string) []string {
	args := append([]string{}, prefix...)
	if vpnRouterLanIfc != "" {
		args = append(args, "--lan-ifc", vpnRouterLanIfc)
	}
	if vpnRouterSubnet != "" {
		args = append(args, "--subnet", vpnRouterSubnet)
	}
	if vpnRouterWifi {
		args = append(args, "--wifi")
		if vpnRouterSSID != "" {
			args = append(args, "--ssid", vpnRouterSSID)
		}
		if vpnRouterPassphrase != "" {
			args = append(args, "--passphrase", vpnRouterPassphrase)
		}
		if vpnRouterBand != "" {
			args = append(args, "--band", vpnRouterBand)
		}
		if vpnRouterChannel != 0 {
			args = append(args, "--channel", strconv.Itoa(vpnRouterChannel))
		}
		if vpnRouterCountry != "" {
			args = append(args, "--country", vpnRouterCountry)
		}
		if vpnRouterOpenWiFi {
			args = append(args, "--open")
		}
	}
	if vpnRouterMeshGW {
		args = append(args, "--mesh-gateway")
		if vpnRouterMeshGWCIDR != "" {
			args = append(args, "--mesh-gateway-cidr", vpnRouterMeshGWCIDR)
		}
		if vpnRouterMeshTLS {
			args = append(args, "--mesh-gateway-tls")
		}
	}
	return args
}
