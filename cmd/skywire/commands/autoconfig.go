// Package commands cmd/skywire/commands/autoconfig.go c4-vis-cli
//
// `skywire autoconfig` is the single entry point operators use to
// (re)generate the visor config and (re)start the service. The shape
// of the output — paths, owner, systemd unit — is driven entirely by
// the SKYENV file (default /etc/skywire.conf, with one level of
// SKYENV= redirect honored by pkg/cmdutil/skyenv).
//
// Identity model:
//
//	PKGENV=true  → /opt/skywire/* paths, system-level systemd unit.
//	               When SKYWIRE_USER=name is also set in the file,
//	               autoconfig writes a drop-in pinning User= and
//	               chowns /opt/skywire/* to that user, so the visor
//	               runs as them.
//
//	USRENV=true  → $HOME-based paths, user-level systemd unit
//	               (`systemctl --user`).
//
//	neither set  → euid==0 falls back to PKGENV behavior, otherwise
//	               USRENV. This preserves the legacy "root install"
//	               flow for operators who haven't migrated.
//
//	OUTPUT=path  → overrides the config path either mode picked, and
//	               is passed on as `cli config gen -o <path>`. A
//	               relative path resolves against the CURRENT WORKING
//	               DIRECTORY (what `config gen -o` does), which is how
//	               a repo-local dev loop keeps ./skywire-config.json in
//	               sync with ./skywire.conf. The unit (system vs
//	               --user) still comes from PKGENV/USRENV.
//
// The only env var autoconfig itself reads is SKYENV (the path to
// the env file). Everything else lives inside that file.
package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	cliconfig "github.com/skycoin/skywire/cmd/skywire-cli/commands/config"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
	"github.com/skycoin/skywire/pkg/util/pathutil"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Color codes for terminal output
const (
	colorReset  = "\033[0m"
	colorRed    = "\033[0;31m"
	colorGreen  = "\033[0;32m"
	colorYellow = "\033[0;33m"
	colorBlue   = "\033[1;34m"
	colorPurple = "\033[0;35m"
	colorCyan   = "\033[0;36m"
	colorBold   = "\033[1m"
)

// systemdDropIn is where autoconfig writes a per-install User= /
// Group= override. systemd merges *.conf files in this directory
// over the package-shipped unit; touching the unit file directly
// would be clobbered by the next package upgrade.
const systemdDropIn = "/etc/systemd/system/skywire.service.d/skywire-user.conf"

// deploymentDropIn sets SKYDEPLOY on the visor unit.
var deploymentDropIn = "/etc/systemd/system/skywire.service.d/skywire-deployment.conf"

// autoconfigVals holds the runtime values of the autoconfig flags.
// Lives at package level so the Run function can read them; the
// pkg/skywireconfig/autoconfigcmd factory wires the bindings.
var autoconfigVals autoconfigcmd.Values

func init() {
	autoconfigCmd = autoconfigcmd.New(&autoconfigVals)
	// Preserved from the pre-factory inlined version. The factory
	// produces a generic, non-hidden command; the binary makes it
	// hidden so it doesn't pollute the top-level help listing
	// (operators reach it via the autoconfig package install
	// step, not via interactive discovery).
	autoconfigCmd.Hidden = true
	autoconfigCmd.Run = autoconfigRun
	help := autoconfigCmd.HelpFunc()
	autoconfigCmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		showSkyenvDefaults(c)
		help(c, args)
	})
	RootCmd.AddCommand(autoconfigCmd)
}

// showSkyenvDefaults puts the values in the skywire.conf autoconfig would edit
// in place of the flag defaults, for --help only. A flag left out keeps that
// value, since only the flags passed are written.
func showSkyenvDefaults(c *cobra.Command) {
	path := skyenvfile.Path()
	vals, err := skyenvfile.Values(path)
	if err != nil {
		return
	}
	for _, f := range autoconfigcmd.Describe() {
		v, ok := vals[f.EnvKey]
		if f.EnvKey == "" || f.EnvNegate || !ok {
			continue
		}
		if f.EnvFormat == string(autoconfigcmd.EnvFormatBashArray) {
			v = strings.Join(strings.Fields(v), ",")
		}
		if fl := c.Flags().Lookup(f.Name); fl != nil {
			fl.DefValue = v
		}
	}
	c.Long += "\n\nDefaults shown are the values in " + path + "; a flag you leave out keeps its value."
}

// collectSkyenvEdits walks the autoSet* flags and assembles the list
// of edits to apply to /etc/skywire.conf. Only flags the operator
// actually passed are included — un-passed flags leave the
// corresponding lines untouched.
//
// The flag → SKYENV mapping is authoritatively defined in
// pkg/skywireconfig/autoconfigcmd.EnvMap(); for the actual
// VALUES we read from autoconfigVals via tiny switch helpers.
// Keeping the mapping there means the WASM consumer (apt-repo
// install page) and this Run-path agree on which env var each
// flag writes.
func collectSkyenvEdits(cmd *cobra.Command) []skyenvEdit {
	var edits []skyenvEdit

	// Bool-pair helper: --flag wins over --no-flag if both somehow set,
	// but cobra normally only sees one per invocation.
	addBool := func(key, onName, offName string, on, off bool) {
		switch {
		case cmd.Flags().Changed(onName) && on:
			edits = append(edits, skyenvEdit{Key: key, Value: formatSkyenvBool(true), Raw: "true"})
		case cmd.Flags().Changed(offName) && off:
			edits = append(edits, skyenvEdit{Key: key, Value: formatSkyenvBool(false), Raw: "false"})
		}
	}
	addSoloBool := func(key, name string, val bool) {
		if cmd.Flags().Changed(name) {
			edits = append(edits, skyenvEdit{Key: key, Value: formatSkyenvBool(val), Raw: formatSkyenvBool(val)})
		}
	}
	addString := func(key, name, val string) {
		if cmd.Flags().Changed(name) {
			edits = append(edits, skyenvEdit{Key: key, Value: formatSkyenvString(val), Raw: val})
		}
	}
	addArray := func(key, name, val string) {
		if cmd.Flags().Changed(name) {
			edits = append(edits, skyenvEdit{Key: key, Value: formatSkyenvBashArray(val), Raw: val})
		}
	}
	addInt := func(key, name string, val int) {
		if cmd.Flags().Changed(name) {
			edits = append(edits, skyenvEdit{Key: key, Value: formatSkyenvInt(val), Raw: formatSkyenvInt(val)})
		}
	}

	// Hypervisor / identity
	addArray("HYPERVISORPKS", "hvpks", autoconfigVals.Hvpks)
	addArray("WSPEERS", "ws-peer", autoconfigVals.WSPeers)
	addBool("ISHYPERVISOR", "ishv", "no-ishv", autoconfigVals.Ishv, autoconfigVals.NoIshv)
	addString("HVDESKADDR", "hvdeskaddr", autoconfigVals.HvDeskAddr)
	addBool("ENABLEPKENDPOINT", "pk-endpoint", "no-pk-endpoint", autoconfigVals.PkEndpoint, autoconfigVals.NoPkEndpoint)
	addBool("HVAUTH", "hv-auth", "no-hv-auth", autoconfigVals.HvAuth, autoconfigVals.NoHvAuth)
	addString("HVHTTPADDR", "hvaddr", autoconfigVals.HvAddr)
	addString("SK", "sk", autoconfigVals.SecretKey)
	addString("VERSION", "version", autoconfigVals.Version)

	// Visor public/private + autoconnect
	addString("REWARDSKYADDR", "rewardaddr", autoconfigVals.RewardAddr)
	addString("ALERTEMAIL", "alert-email", autoconfigVals.AlertEmail)
	addBool("VISORISPUBLIC", "public", "no-public", autoconfigVals.Public, autoconfigVals.NoPublic)
	addSoloBool("DISPLAYNODEIP", "publicip", autoconfigVals.PublicIP)
	addSoloBool("DISABLEPUBLICAUTOCONN", "disable-public-autoconn", autoconfigVals.DisablePubAuto)

	// Service discovery / deployment
	addArray("SVCCONFADDR", "url", autoconfigVals.URL)
	addString("SVCCONF", "svcconf", autoconfigVals.SvcConf)
	addInt("MINDMSGSESS", "minsess", autoconfigVals.MinSess)
	addInt("MAXTRANSPORTS", "maxtransports", autoconfigVals.MaxTransports)
	addInt("MINHOPS", "min-hops", autoconfigVals.MinHops)
	addInt("ARTRANSPORTLIMIT", "ar-transport-limit", autoconfigVals.ARTransportLimit)
	addSoloBool("NODIRECTTRANSPORTS", "no-direct-transports", autoconfigVals.NoDirectTransports)
	addSoloBool("PTYRPCEXEC", "pty-rpc-exec", autoconfigVals.PtyRPCExec)
	addArray("STUNSERVERS", "stun", autoconfigVals.StunServers)
	addArray("DMSGSERVERS", "dmsg-servers", autoconfigVals.DmsgServers)

	// Transport ports
	addInt("STCPRPORT", "stcpr", autoconfigVals.StcprPort)
	addInt("SUDPHPORT", "sudph", autoconfigVals.SudphPort)
	addInt("TRANSPORTPORT", "transport-port", autoconfigVals.TransportPort)
	addInt("LANDMSGPORT", "lan-dmsg-port", autoconfigVals.LanDmsgPort)
	addString("LANDMSGPUBLIC", "lan-dmsg-public", autoconfigVals.LanDmsgPublic)
	addString("DMSGSERVERCONF", "dmsg-server-conf", autoconfigVals.DmsgServerConf)
	addBool("DMSGSERVER", "dmsg-server", "no-dmsg-server", autoconfigVals.DmsgServer, autoconfigVals.NoDmsgServer)
	addString("DMSGSERVERPUBLIC", "dmsg-server-public", autoconfigVals.DmsgServerPublic)
	addString("DEPLOYMENT", "deployment", autoconfigVals.Deployment)
	addString("DEPLOYMENTREDIS", "deployment-redis", autoconfigVals.DeploymentRedis)
	addString("DEPLOYMENTWSSSUFFIX", "deployment-wss-suffix", autoconfigVals.DeploymentWSSSuffix)
	addString("SKYDEPLOY", "skydeploy", autoconfigVals.Skydeploy)
	addString("DMSGSERVERWSTLS", "dmsg-server-ws-tls", autoconfigVals.DmsgServerWSTLS)

	// Whitelists
	addArray("DMSGPTYPKS", "dmsgpty-pks", autoconfigVals.DmsgptyPks)
	addArray("SURVEYPKS", "survey", autoconfigVals.SurveyPks)
	addArray("ROUTESETUPPKS", "routesetup", autoconfigVals.RouteSetupPKs)
	addArray("TPSETUPPKS", "tpsetup", autoconfigVals.TransportSetup)

	// Route calculation
	addSoloBool("CALCULATEROUTES", "calculate-routes", autoconfigVals.CalculateRoutes)
	addSoloBool("FLIGHTRECORDER", "flight-recorder", autoconfigVals.FlightRecorder)
	addSoloBool("MUXFEC", "mux-fec", autoconfigVals.MuxFEC)
	addSoloBool("HVUIDISABLE", "hv-ui-disable", autoconfigVals.HvUIDisable)
	addString("POLICYPERDIAL", "policy", autoconfigVals.PolicyPerDial)
	addString("MEMORYLIMIT", "memory-limit", autoconfigVals.MemoryLimit)
	addInt("AUTOCONNMAXTOTAL", "autoconn-max-total", autoconfigVals.AutoconnMaxTotal)
	addInt("AUTOCONNSITELINKS", "autoconn-site-links", autoconfigVals.AutoconnSiteLinks)
	addString("AUTOCONNMAXPERTYPE", "autoconn-max-per-type", autoconfigVals.AutoconnMaxPerType)

	// VPN server
	addBool("VPNSERVER", "vpnserver", "no-vpnserver", autoconfigVals.VpnServer, autoconfigVals.NoVpnServer)
	addSoloBool("VPNROUTER", "vpnrouter", autoconfigVals.VpnRouter)
	addString("VPNROUTERLANIFC", "vpnrouter-lan-ifc", autoconfigVals.VpnRouterLanIfc)
	addString("VPNROUTERSUBNET", "vpnrouter-subnet", autoconfigVals.VpnRouterSubnet)
	addSoloBool("VPNROUTERWIFI", "vpnrouter-wifi", autoconfigVals.VpnRouterWifi)
	addString("VPNROUTERSSID", "vpnrouter-ssid", autoconfigVals.VpnRouterSSID)
	addString("VPNROUTERPASSPHRASE", "vpnrouter-passphrase", autoconfigVals.VpnRouterPassphrase)
	addString("VPNROUTERBAND", "vpnrouter-band", autoconfigVals.VpnRouterBand)
	addInt("VPNROUTERCHANNEL", "vpnrouter-channel", autoconfigVals.VpnRouterChannel)
	addString("VPNROUTERCOUNTRY", "vpnrouter-country", autoconfigVals.VpnRouterCountry)
	addSoloBool("VPNROUTEROPEN", "vpnrouter-open", autoconfigVals.VpnRouterOpenWiFi)
	addSoloBool("VPNROUTERMESHGW", "vpnrouter-mesh-gateway", autoconfigVals.VpnRouterMeshGW)
	addString("VPNROUTERMESHGWCIDR", "vpnrouter-mesh-gateway-cidr", autoconfigVals.VpnRouterMeshGWCIDR)
	addSoloBool("VPNROUTERMESHTLS", "vpnrouter-mesh-gateway-tls", autoconfigVals.VpnRouterMeshTLS)
	addString("VPNKS", "killsw", autoconfigVals.VpnKillSw)
	addString("ADDVPNPK", "addvpn", autoconfigVals.AddVpn)
	addArray("VPNSERVERWL", "vpnwl", autoconfigVals.VpnWl)
	addString("VPNSEVERSECURE", "secure", autoconfigVals.VpnSecure)
	addString("VPNSEVERNETIFC", "netifc", autoconfigVals.VpnNetIfc)

	// Proxy
	addBool("PROXYSERVER", "proxyserver", "no-proxyserver", autoconfigVals.ProxyServer, autoconfigVals.NoProxyServer)
	addString("PROXYCLIENTPK", "proxyclientpk", autoconfigVals.ProxyClientPK)
	addSoloBool("STARTPROXYCLIENT", "startproxyclient", autoconfigVals.StartProxyCli)
	addArray("PROXYSERVERWL", "proxywl", autoconfigVals.ProxyWl)

	// SOCKS5 web bridges
	addBool("DMSGWEB", "dmsgweb", "no-dmsgweb", autoconfigVals.Dmsgweb, autoconfigVals.NoDmsgweb)
	addBool("SKYNETWEB", "skynetweb", "no-skynetweb", autoconfigVals.Skynetweb, autoconfigVals.NoSkynetweb)
	addString("DMSGWEBUPSTREAM", "dmsgweb-upstream", autoconfigVals.DmsgwebUpstream)
	addString("SKYNETWEBUPSTREAM", "skynetweb-upstream", autoconfigVals.SkynetwebUpstream)
	addString("DMSGWEBADDR", "dmsgweb-addr", autoconfigVals.DmsgwebAddr)
	addString("SKYNETWEBADDR", "skynetweb-addr", autoconfigVals.SkynetwebAddr)
	addArray("RESOLVERS", "resolvers", autoconfigVals.Resolvers)
	addString("DMSGWEBSK", "dmsgweb-sk", autoconfigVals.DmsgwebSK)
	addString("DMSGRELAYADDR", "dmsg-relay-addr", autoconfigVals.DmsgRelayAddr)
	addString("DMSGRELAYKEYS", "dmsg-relay-keys", autoconfigVals.DmsgRelayKeys)
	addSoloBool("NODMSGRELAY", "no-dmsg-relay", autoconfigVals.NoDmsgRelay)

	// Embedded Wisp server
	addString("WISPSOCKS", "wisp-socks", autoconfigVals.WispSOCKS)

	// Skychat
	addBool("SKYCHAT", "skychat", "no-skychat", autoconfigVals.Skychat, autoconfigVals.NoSkychat)
	addString("SKYCHATADDR", "chataddr", autoconfigVals.ChatAddr)
	addBool("SKYCHATPORTLESS", "chatportless", "no-chatportless", autoconfigVals.ChatPortless, autoconfigVals.NoChatPortless)
	addBool("SKYCHATPAIR", "servechatpair", "no-servechatpair", autoconfigVals.ServeChatPair, autoconfigVals.NoServeChatPair)

	// Skymail bridge
	addBool("SKYMAILBRIDGE", "skymail-bridge", "no-skymail-bridge", autoconfigVals.SkymailBridge, autoconfigVals.NoSkymailBridge)

	// Skycoin daemon
	addBool("SKYCOIND", "skycoind", "no-skycoind", autoconfigVals.Skycoind, autoconfigVals.NoSkycoind)
	addString("SKYCOIND_FIBER_TOML", "skycoindfiber", autoconfigVals.SkycoindFiber)
	addString("SKYCOIND_API_SETS", "skycoindapi", autoconfigVals.SkycoindAPI)
	addString("SKYCOIND_USER", "skycoindUSER", autoconfigVals.SkycoindUser)
	addArray("SKYCOIND_INSTANCES", "skycoindinstances", autoconfigVals.SkycoindInstances)
	addString("SKYCOIND_FLAGS", "skycoindflags", autoconfigVals.SkycoindFlags)

	// Skycoin web wallet
	addBool("SKYCOINWEB", "skycoinweb", "no-skycoinweb", autoconfigVals.Skycoinweb, autoconfigVals.NoSkycoinweb)
	addString("SKYCOINWEBADDR", "skycoinwebaddr", autoconfigVals.SkycoinwebAddr)
	addArray("SKYCOINWEBNODES", "skycoinwebnodes", autoconfigVals.SkycoinwebNodes)
	addString("SKYCOINWEBWALLET", "skycoinwebwallet", autoconfigVals.SkycoinwebWallet)
	addString("SKYCOINWEBELECTRUM", "skycoinwebelectrum", autoconfigVals.SkycoinwebElectrum)
	addString("SKYCOINWEBUSER", "skycoinwebuser", autoconfigVals.SkycoinwebUser)

	// Visor runtime
	addString("BINPATH", "binpath", autoconfigVals.BinPath)
	addString("LOGLVL", "loglvl", autoconfigVals.LogLevel)
	addString("SHUTDOWNTIMEOUT", "timeout", autoconfigVals.ShutdownTimeout)
	addString("REGTIMEOUT", "regtimeout", autoconfigVals.RegTimeout)

	return edits
}

// resolvedConfig captures the answers autoconfig derives from the
// skyenv file once, so every step downstream agrees on which paths
// and which systemd unit to operate on.
type resolvedConfig struct {
	skyenvPath  string // resolved env file path (after SKYENV= redirect)
	usrEnv      bool
	pkgEnv      bool
	skywireUser string // owner for PKGENV paths; empty = no chown
	// deployment is DEPLOYMENT, a whole deployment this visor runs. skydeploy
	// is SKYDEPLOY, the services-config the visor uses in place of prod's.
	deployment  string
	skydeploy   string
	configPath  string // resolved skywire.json path
	useUserUnit bool   // true = `systemctl --user`, false = system unit
	noRestart   bool   // --no-restart: apply config but skip the service restart (pty-safe)
	// outputSet records that ${OUTPUT} in the skyenv file — not the
	// PKGENV/USRENV default — decided configPath. generateConfig then
	// pins `cli config gen -o <configPath>` instead of -p/-u.
	outputSet bool
	// skyenvMissing is true when SKYENV names a file that does not
	// exist. The parser treats a missing env file as "no variables
	// set", so every value silently falls back to its flag default —
	// the single most confusing way for autoconfig to go wrong.
	skyenvMissing bool
}

// autoconfigCmd is constructed in init() via the autoconfigcmd factory
// so the flag set is shared with WASM consumers (apt-repo install
// page). Use, Short, Long, and flag bindings all come from the
// factory; this file only contributes Hidden=true and the Run body.
var autoconfigCmd *cobra.Command

// autoconfigRun is the Run function attached to autoconfigCmd in
// init(). Extracted from the pre-factory inline closure so the
// init body stays small.
func autoconfigRun(cmd *cobra.Command, args []string) {
	if cmdutil.Getenv("NOAUTOCONFIG") == "true" {
		cmdutil.Println("autoconfiguration disabled. to configure and start skywire run: skywire autoconfig")
		cmdutil.Exit(0)
	}

	msg2("Configuring skywire")

	// Resolve the skyenv path FIRST so we know which file to create and
	// edit — same lookup the downstream stages use, just lifted up.
	pre := resolveConfig()
	target := pre.skyenvPath
	if target == "" {
		target = defaultSkyenvPath()
	}

	// Create the SKYENV file from the template when it is absent, on the
	// same terms the deb/arch install hook uses:
	//
	//	[[ ! -f /etc/skywire.conf ]] && skywire cli config gen -pqQ /etc/skywire.conf
	//
	// It is generate-once-if-absent and NEVER an overwrite, so operator
	// edits survive every later run. Installs with no packaging hook — a
	// `go install`, a release binary unpacked by hand, the browser visor —
	// otherwise never get the file at all: every knob in it is invisible
	// because there is nothing to read, and `--<flag>` below dies because
	// skyenvfile.Update can only edit a file that already exists.
	//
	// A failure here is NOT fatal: an unwritable /etc is a perfectly
	// ordinary unprivileged run, and autoconfig still generates a config
	// from flags and defaults exactly as it did before. Only an edit that
	// was actually requested still fails loudly, below.
	if skyenvMistyped(pre) {
		cmdutil.Printf("%s>>> FATAL:%s SKYENV=%s does not exist, and %s does\n", colorRed, colorReset, cmdutil.Getenv("SKYENV"), pre.configPath)
		cmdutil.Printf("            going on would replace that config with one made of defaults\n")
		cmdutil.Exit(1)
	}
	if created, err := ensureSkyenvFile(target, pre.pkgEnv); err != nil {
		msg3(fmt.Sprintf("%scould not create %s: %v%s", colorYellow, target, err, colorReset))
	} else if created {
		msg3(fmt.Sprintf("Wrote conf template to %s%s%s", colorPurple, target, colorReset))
		// The file exists now, so re-resolve: every later stage sources it.
		pre = resolveConfig()
	}

	// Apply any operator-requested skywire.conf edits before
	// the rest of autoconfig sources the file. Each `--flag`
	// rewrites the corresponding env line in place (uncomment +
	// new value), preserving every other line. The subsequent
	// `cli config gen` invocation reads the updated file via
	// SKYENV so the new values take effect on the same run.
	edits := collectSkyenvEdits(cmd)
	if len(edits) > 0 {
		if err := updateSkyenvFile(target, edits); err != nil {
			cmdutil.Printf("%s>>> FATAL:%s could not update %s: %v\n", colorRed, colorReset, target, err)
			cmdutil.Exit(1)
		}
		editedKeys := make([]string, 0, len(edits))
		for _, e := range edits {
			editedKeys = append(editedKeys, e.Key)
		}
		msg3(fmt.Sprintf("Updated %s%s%s: %s", colorPurple, target, colorReset, strings.Join(editedKeys, " ")))
	}

	versionOut, err := selfVersion()
	if err == nil {
		version := strings.TrimSpace(string(versionOut))
		if !strings.Contains(version, "unknown") {
			msg2(fmt.Sprintf("version: %s", strings.Fields(version)[len(strings.Fields(version))-1]))
		}
	}

	hvArg := ""
	if len(args) > 0 {
		hvArg = args[0]
	}

	resolved := resolveConfig()

	// SKYENV names a file that isn't there. The skyenv parser reports a
	// missing file as "no variables set", so continuing would write a
	// config built entirely from flag defaults — no SK, no hypervisors,
	// is_public false — over whatever the operator already had. Stop.
	if resolved.skyenvMissing {
		cmdutil.Printf("%s>>> FATAL:%s SKYENV=%s does not exist\n", colorRed, colorReset, cmdutil.Getenv("SKYENV"))
		cmdutil.Printf("            a missing skyenv file reads as empty, so every value would fall back to its default\n")
		cmdutil.Exit(1)
	}

	if err := generateConfig(resolved, hvArg, edits); err != nil {
		cmdutil.Printf("%s>>> FATAL:%s %v\n", colorRed, colorReset, err)
		cmdutil.Exit(1)
	}
	if err := exportDeployment(&resolved); err != nil {
		cmdutil.Printf("%s>>> FATAL:%s %v\n", colorRed, colorReset, err)
		cmdutil.Exit(1)
	}

	if _, err := os.Stat(resolved.configPath); errors.Is(err, fs.ErrNotExist) {
		mode := "PKGENV"
		if resolved.usrEnv {
			mode = "USRENV"
		}
		if resolved.outputSet {
			mode = "OUTPUT"
		}
		cmdutil.Printf("%s>>> FATAL:%s expected config file not found at %s\n", colorRed, colorReset, resolved.configPath)
		cmdutil.Printf("            autoconfig resolved mode=%s from %s\n", mode, func() string {
			if resolved.skyenvPath != "" {
				return resolved.skyenvPath
			}
			return "implicit fallback (no " + defaultSkyenvPath() + ")"
		}())
		cmdutil.Printf("            if %s is commented out in %s, uncomment it and re-run `skywire autoconfig`\n",
			mode, func() string {
				if resolved.skyenvPath != "" {
					return resolved.skyenvPath
				}
				return defaultSkyenvPath()
			}())
		cmdutil.Exit(100)
	}
	msg3(fmt.Sprintf("%sSkywire%s configuration updated\nconfig path: %s%s%s", colorBlue, colorReset, colorPurple, resolved.configPath, colorReset))

	// PKGENV mode: keep the systemd drop-in in sync with
	// SKYWIRE_USER. When SKYWIRE_USER is set, write a drop-in
	// pinning User= and chown the install to that user. When it's
	// unset (or the operator switched away from it), tear down a
	// previously-written drop-in so the unit reverts to running
	// as root — otherwise the stale `User=<old_user>` would
	// either fail CHDIR (if that user no longer has access to
	// the install) or fail the visor's `--pkg requires root`
	// pre-run check (because the drop-in still pins a non-root
	// User= even though the operator's policy changed).
	//
	// Only meaningful when invoked as root: chowning root-owned
	// files and writing under /etc/systemd/system/ both need it.
	// When run as the target user already, we skip both branches
	// and let the operator manage them out of band.
	if runtime.GOOS == "linux" && !resolved.usrEnv && os.Geteuid() == 0 {
		daemonReload := false
		switch {
		case resolved.skywireUser != "":
			if _, err := user.Lookup(resolved.skywireUser); err != nil {
				// The service would not start as a user that does not exist.
				cmdutil.Printf("%sWarning:%s SKYWIRE_USER=%s is ignored: %v\n", colorYellow, colorReset, resolved.skywireUser, err)
				break
			}
			if err := writeSystemdDropIn(resolved.skywireUser); err != nil {
				cmdutil.Printf("%sWarning:%s could not write systemd drop-in %s: %v\n", colorYellow, colorReset, systemdDropIn, err)
			} else {
				msg3(fmt.Sprintf("Wrote %s (User=%s)", systemdDropIn, resolved.skywireUser))
				daemonReload = true
			}
			if err := chownInstall(resolved.skywireUser); err != nil {
				cmdutil.Printf("%sWarning:%s chown %s failed: %v\n", colorYellow, colorReset, skyenv.SkywirePath, err)
			}
		default:
			// SKYWIRE_USER unset → ensure no stale drop-in is
			// present that would still pin the unit to a
			// non-root user. Idempotent: silent when there's
			// nothing to remove.
			if _, statErr := os.Stat(systemdDropIn); statErr == nil {
				if err := os.Remove(systemdDropIn); err != nil {
					cmdutil.Printf("%sWarning:%s could not remove stale drop-in %s: %v\n", colorYellow, colorReset, systemdDropIn, err)
				} else {
					msg3(fmt.Sprintf("Removed stale %s (SKYWIRE_USER unset)", systemdDropIn))
					// Also drop the parent dir if it's now empty.
					_ = os.Remove(filepath.Dir(systemdDropIn)) //nolint:errcheck
					daemonReload = true
				}
			}
		}
		if changed, err := syncDeploymentDropIn(resolved.skydeploy); err != nil {
			cmdutil.Printf("%sWarning:%s could not update %s: %v\n", colorYellow, colorReset, deploymentDropIn, err)
		} else if changed {
			msg3(fmt.Sprintf("Updated %s (SKYDEPLOY=%s)", deploymentDropIn, resolved.skydeploy))
			daemonReload = true
		}
		if daemonReload {
			systemctlRun("daemon-reload")
		}
	}

	// SKYBIAN auto-start: legacy appliance bootstrap. Limited to
	// PKGENV mode; user-mode appliances aren't a thing.
	// Linux-only — Windows service registration is the Phase 2
	// piece of the autoconfig parity project (see project memory
	// project_windows_autoconfig_parity.md). For now Windows
	// operators run `skywire visor` directly after autoconfig.
	if runtime.GOOS == "linux" && !resolved.useUserUnit && cmdutil.Getenv("SKYBIAN") == "true" {
		msg3("Enabling skywire service and starting...")
		systemctlRun("enable", "--now", "skywire.service")
	}

	restartOrPrompt(resolved)

	// Public key — read from the freshly-generated config rather
	// than spawning another `skywire cli visor pk` (which would
	// race against a still-restarting visor RPC port).
	conf, err := visorconfig.ReadFile(resolved.configPath)
	pubkey := ""
	if err == nil && conf != nil {
		pubkey = conf.PK.Hex()
	}

	if pubkey != "" {
		msg2(fmt.Sprintf("Visor Public Key:\n%s%s%s", colorGreen, pubkey, colorReset))
	}

	hypervisor := conf != nil && conf.Hypervisor != nil && conf.Hypervisor.Enable

	if hypervisor {
		// Derive the UI port from the config rather than hardcoding :8000 —
		// the platform default differs (js binds :8001) and the operator may
		// have overridden hypervisor.http_addr.
		hvAddr := visorconfig.HTTPAddr()
		if conf.Hypervisor != nil && conf.Hypervisor.HTTPAddr != "" {
			hvAddr = conf.Hypervisor.HTTPAddr
		}
		hvPort := hvAddr
		if i := strings.LastIndex(hvPort, ":"); i >= 0 {
			hvPort = hvPort[i+1:]
		}
		hvLocalHost, hvAllInterfaces, hvLoopback := hypervisorUIHost(hvAddr)
		msg2(fmt.Sprintf("Hypervisor UI Starting now on:\n%shttp://%s%s", colorRed, net.JoinHostPort(hvLocalHost, hvPort), colorReset))
		if hvLoopback {
			msg2("The hypervisor UI only serves this machine. To reach it from the LAN,\nset HVHTTPADDR=':8000' in skywire.conf and run autoconfig again.")
		}
		if conf.Hypervisor != nil && conf.Hypervisor.EffectiveDeskAddr() != "" {
			deskPort := conf.Hypervisor.EffectiveDeskAddr()
			if i := strings.LastIndex(deskPort, ":"); i >= 0 {
				deskPort = deskPort[i+1:]
			}
			msg2(fmt.Sprintf("Desk (the wasm-visor hypervisor UI) on:\n%shttp://127.0.0.1:%s%s", colorRed, deskPort, colorReset))
		}
		// LAN addresses only reach a UI bound to every interface.
		lanIPs := getLANIPs()
		if hvAllInterfaces && len(lanIPs) > 0 {
			hvURLs := "Hypervisor UI LAN access:"
			for _, ip := range lanIPs {
				hvURLs += fmt.Sprintf("\n%shttp://%s:%s%s", colorYellow, ip, hvPort, colorReset)
			}
			msg2(hvURLs)
		}
	} else {
		msg2(fmt.Sprintf("%sSkywire%s starting without Hypervisor UI", colorBlue, colorReset))
	}

	if conf != nil && len(conf.Hypervisors) > 0 {
		hvPKs := ""
		for _, hvPK := range conf.Hypervisors {
			hvPKs += hvPK.String() + "\n"
		}
		msg2(fmt.Sprintf("Remote Hypervisor Public Key:\n%s%s%s", colorPurple, strings.TrimSpace(hvPKs), colorReset))
	}

	rewardOut, err := selfRewardAddress()
	if err == nil && len(rewardOut) > 0 {
		msg2(fmt.Sprintf("skycoin reward address:\n%s%s%s", colorGreen, strings.TrimSpace(string(rewardOut)), colorReset))
	}

	if autoconfigVals.Verbose {
		printWelcome(pubkey, hypervisor)
	}

	// Platform-specific final step. Native: no-op (the service restart
	// already happened in restartOrPrompt, asynchronously). js/wasm:
	// starts the visor in the FOREGROUND — the browser has no init
	// system, so autoconfig itself becomes the visor process, exactly
	// like running `skywire visor -c <path>` in the terminal.
	finishAutoconfig(resolved)
}

// skyenvMistyped reports that SKYENV names a file that is not there although a config was
// already made. The default file may be missing, it is created from the template.
func skyenvMistyped(r resolvedConfig) bool {
	if !r.skyenvMissing {
		return false
	}
	if named, err := filepath.Abs(r.skyenvPath); err == nil && named == defaultSkyenvPath() {
		return false
	}
	_, err := os.Stat(r.configPath)
	return err == nil
}

// resolveConfig reads the skyenv file and translates it to the
// concrete answers downstream code needs. Falls back gracefully to
// the legacy PKGENV-on-root behavior when the file is silent.
func resolveConfig() resolvedConfig {
	r := resolvedConfig{}
	r.noRestart = autoconfigVals.NoRestart
	r.skyenvPath = cmdutil.Getenv("SKYENV")
	if r.skyenvPath == "" {
		candidate := defaultSkyenvPath()
		if _, err := os.Stat(candidate); err == nil {
			r.skyenvPath = candidate
		}
	} else {
		// An explicit SKYENV is an assertion that THIS file holds the
		// settings. Absolutize it so the `cli config gen` subprocess
		// resolves the same file regardless of its own working
		// directory, and record a miss so the caller can fail loudly
		// instead of silently generating an all-defaults config.
		// SKYENV is an operator-supplied path by design — naming the
		// env file is the whole point of the variable, and the parser
		// below reads it either way. This only checks whether it exists.
		if _, err := os.Stat(r.skyenvPath); err != nil { //nolint:gosec
			r.skyenvMissing = true
		} else if abs, err := filepath.Abs(r.skyenvPath); err == nil {
			r.skyenvPath = abs
		}
	}

	r.pkgEnv = cmdutil.SkyenvBool("${PKGENV:-false}", r.skyenvPath)
	r.usrEnv = cmdutil.SkyenvBool("${USRENV:-false}", r.skyenvPath)
	r.skywireUser = cmdutil.SkyenvString("${SKYWIRE_USER:-}", r.skyenvPath)
	r.deployment = cmdutil.SkyenvString("${DEPLOYMENT:-}", r.skyenvPath)
	r.skydeploy = cmdutil.SkyenvString("${SKYDEPLOY:-}", r.skyenvPath)

	// Implicit fallback when neither flag is set in the env file:
	// root → package mode, otherwise user mode. Mirrors what the
	// `config gen` defaults already produce.
	if !r.pkgEnv && !r.usrEnv {
		if os.Geteuid() == 0 {
			r.pkgEnv = true
		} else {
			r.usrEnv = true
		}
	}

	switch {
	case r.usrEnv:
		r.configPath = filepath.Join(visorconfig.HomePath(), skyenv.ConfigName)
		r.useUserUnit = true
	default: // pkgEnv
		r.configPath = visorconfig.SkywireConfig()
		r.useUserUnit = false
	}

	// ${OUTPUT} in the skyenv file overrides the mode-derived path.
	// `cli config gen` already reads OUTPUT as the default for -o, so
	// without this autoconfig generated into OUTPUT while stat-checking,
	// reporting and (on the next run) reading the PKGENV/USRENV path —
	// the same class of divergence the -p/-u propagation fixed.
	//
	// A relative OUTPUT resolves against the CURRENT WORKING DIRECTORY,
	// not the skyenv file's directory. That is what `cli config gen -o`
	// itself does (its PreRun runs filepath.Abs on the value), and
	// autoconfig's whole job here is to agree with the generator. It is
	// also what the repo-local dev loop wants: it cds to the repo root
	// and OUTPUT='./skywire-config.json' is the visor's config there.
	if out := cmdutil.SkyenvString("${OUTPUT}", r.skyenvPath); out != "" {
		r.outputSet = true
		r.configPath = out
		if abs, err := filepath.Abs(out); err == nil {
			r.configPath = abs
		}
		// The unit choice stays with PKGENV/USRENV: OUTPUT says where the
		// JSON lives, not who runs the service.
	}
	return r
}

// generateConfig invokes `skywire cli config gen` with regen +
// hide flags. -p/-u is propagated from the autoconfig-resolved mode
// so cli config gen writes to the SAME absolute config path that
// autoconfig resolved.
//
// History: an earlier version intentionally OMITTED -p/-u under the
// theory that cli config gen would re-derive PKGENV/USRENV from the
// SKYENV file via scriptExecBool. That theory only holds when
// PKGENV=true (or USRENV=true) is set explicitly in /etc/skywire.conf.
// In the common operator case where neither key is set,
// resolveConfig auto-elects pkgEnv via `os.Geteuid() == 0`, but cli
// config gen — running as a separate process — sees both flags
// default to false, falls through to the relative-path branch in
// PreRun (`confPath = skyenv.ConfigName`), and writes
// `skywire-config.json` to the autoconfig invoker's cwd (typically
// /root/). The pre-existing `/opt/skywire/skywire.json` stayed
// untouched, autoconfig's downstream `os.Stat` check passed against
// the stale file, the visor restarted on its old config, and
// `cli config show .hypervisors` returned `[]` even though
// HYPERVISORPKS / ISHYPERVISOR were set in the env file. Propagating
// -p/-u from resolvedConfig closes the gap.
func generateConfig(r resolvedConfig, hvArg string, edits []skyenvEdit) error {
	args, printableArgs := buildGenArgs(r, hvArg, edits)

	envPrefix := ""
	if r.skyenvPath != "" {
		envPrefix = fmt.Sprintf("SKYENV=%s ", r.skyenvPath)
	}
	msg3(fmt.Sprintf("Generating skywire config with command:\n  %s%sskywire %s%s", colorCyan, envPrefix, strings.Join(printableArgs, " "), colorReset))

	return execConfigGen(r, args)
}

// buildGenArgs assembles the `cli config gen` invocation. Split out of
// generateConfig so the flag choices — above all which write-target flag
// is pinned — are unit-testable without spawning a subprocess. Returns
// (args actually passed, args shown to the operator).
func buildGenArgs(r resolvedConfig, hvArg string, edits []skyenvEdit) (args, printableArgs []string) {
	// printableArgs is what we PRINT for the operator to copy-paste.
	// Intentionally omits -w (we suppress the noisy fetch logs
	// ourselves). If the install fails, the operator can paste this
	// exact line and see the full debug logging that we hid.
	printableArgs = []string{"cli", "config", "gen", "-r"}

	// args is what we ACTUALLY pass. -w suppresses the success-path
	// JSON dump (echoing the SK + every service URL on every install
	// is noisy and a perceived secret-leak risk on shared terminals).
	args = []string{"cli", "config", "gen", "-r", "-w"}

	// Pin the write target to the path autoconfig resolved.
	//
	// ${OUTPUT} set in the skyenv file → -o <absolute path>. -p/-u are
	// deliberately NOT passed alongside it: gen only consults them when
	// -o is unset, and -u additionally forces the local hypervisor on,
	// which would silently override ISHYPERVISOR=false.
	//
	// Otherwise pin the mode autoconfig resolved. Without this, cli
	// config gen's own scriptExecBool defaults (`${PKGENV:-false}` /
	// `${USRENV:-false}`) silently mis-resolve to false when the env
	// file doesn't set those keys explicitly, and gen writes to a
	// cwd-relative path instead of the absolute /opt/skywire/skywire.json
	// (PKGENV) or ~/skywire-config.json (USRENV) that autoconfig already
	// stat-checks downstream.
	switch {
	case r.outputSet:
		args = append(args, "-o", r.configPath)
		printableArgs = append(printableArgs, "-o", r.configPath)
	case r.usrEnv:
		args = append(args, "-u")
		printableArgs = append(printableArgs, "-u")
	case r.pkgEnv:
		args = append(args, "-p")
		printableArgs = append(printableArgs, "-p")
	}

	switch hvArg {
	case "0":
		args = append(args, "-i")
		printableArgs = append(printableArgs, "-i")
	case "1":
		// no hypervisor
	case "":
		// What skywire.conf says wins, off included.
		if set := cmdutil.SkyenvString("${ISHYPERVISOR:-}", r.skyenvPath); set != "" {
			flag := fmt.Sprintf("--ishv=%t", cmdutil.SkyenvBool("${ISHYPERVISOR:-false}", r.skyenvPath))
			args = append(args, flag)
			printableArgs = append(printableArgs, flag)
			break
		}
		// New install? Default to enabling the local hypervisor.
		// An EXISTING config keeps whatever it has: regen rewrites the
		// whole file, so without re-asserting -i here a hypervisor that
		// was only ever enabled by this same implicit default (no
		// ISHYPERVISOR=true in the env file) would silently lose its UI
		// on the next autoconfig run.
		if _, err := os.Stat(r.configPath); errors.Is(err, fs.ErrNotExist) {
			args = append(args, "-i")
			printableArgs = append(printableArgs, "-i")
		} else if conf, err := visorconfig.ReadFile(r.configPath); err == nil && conf.Hypervisor != nil && conf.Hypervisor.Enable {
			args = append(args, "-i")
			printableArgs = append(printableArgs, "-i")
		}
	default:
		args = append(args, "-j", hvArg)
		printableArgs = append(printableArgs, "-j", hvArg)
	}

	// Platform-specific gen args (js appends --nofetch: the browser
	// can't reach the services-config URL cross-origin, and the
	// embedded fallback is what the fetch failure path would land on
	// anyway — skip the stall).
	extra := extraGenArgs()
	args = append(args, extra...)
	printableArgs = append(printableArgs, extra...)

	// Every edit just written to the SKYENV file, as the gen flag that sets
	// the same thing. gen reads that file into its flag DEFAULTS when the
	// program starts; in a subprocess that is after the edit, in the browser
	// build (which re-enters gen in this process) it is before, and the edit
	// would be lost. Explicit flags make both paths read the same. Keys that
	// the arguments above already carry are left to them.
	for _, e := range edits {
		switch e.Key {
		case "PKGENV", "USRENV", "ISHYPERVISOR", "HYPERVISORPKS":
			continue
		case "DMSGWEBSK":
			// A key is neither printed nor put on a command line others can read.
			if fa, ok := cliconfig.FlagArgsForSkyenv(e.Key, e.Raw); ok && runtime.GOOS == "js" {
				args = append(args, fa...)
			}
			continue
		}
		if fa, ok := cliconfig.FlagArgsForSkyenv(e.Key, e.Raw); ok {
			args = append(args, fa...)
			printableArgs = append(printableArgs, fa...)
		}
	}

	return args, printableArgs
}

// systemctlRun runs systemctl and says so when it fails, as the service then still runs the
// old binary or config.
func systemctlRun(args ...string) {
	out, err := exec.Command("systemctl", args...).CombinedOutput() //nolint:gosec
	if err != nil {
		cmdutil.Printf("%s>>> ERROR:%s systemctl %s: %v\n%s", colorRed, colorReset, strings.Join(args, " "), err, out)
	}
}

// writeSystemdDropIn writes a drop-in that pins User= on the package-shipped
// skywire.service, which then runs with that user's own group.
func writeSystemdDropIn(username string) error {
	content := fmt.Sprintf("# Managed by `skywire autoconfig`. Edits will be overwritten.\n[Service]\nUser=%s\n", username)
	// Systemd drop-in dir + file are intentionally world-readable.
	// systemctl reads these as root regardless, but the operator may
	// also want to inspect them without sudo.
	if err := os.MkdirAll(filepath.Dir(systemdDropIn), 0o755); err != nil { //nolint:gosec
		return err
	}
	return pathutil.FileReplace(systemdDropIn, []byte(content), 0o644)
}

// chownInstall recursively chowns the package install path to the
// configured user. Skipped silently if the user doesn't exist
// (common during a partial install where postinstall hasn't created
// the user yet); the operator sees a warning instead.
//
// Windows: POSIX uid/gid don't translate. SKYWIRE_USER on Windows is
// resolved at Service install time by setting the service's run-as
// account, not by chmodding files — see project memory
// project_windows_autoconfig_parity.md Phase 2 for the ServiceInstall
// integration. Returns nil here so the caller's "Warning: chown
// failed" branch doesn't fire for a no-op.
func chownInstall(username string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	u, err := user.Lookup(username)
	if err != nil {
		return fmt.Errorf("user %q not found: %w", username, err)
	}
	uid, _ := strconv.Atoi(u.Uid) //nolint:errcheck
	gid, _ := strconv.Atoi(u.Gid) //nolint:errcheck
	root := skyenv.SkywirePath
	// Walk root is the package install path (e.g. /opt/skywire) under
	// our control; symlink-TOCTOU isn't a realistic threat for an
	// install-time chown of paths the package itself just laid down.
	return filepath.WalkDir(root, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return os.Lchown(path, uid, gid) //nolint:gosec
	})
}

func printWelcome(pubkey string, hypervisor bool) {
	rewardOut, err := selfRewardAddress()
	if err == nil && len(rewardOut) > 0 {
		msg2(fmt.Sprintf("skycoin reward address:\n%s%s%s", colorGreen, strings.TrimSpace(string(rewardOut)), colorReset))
		msg2(fmt.Sprintf("reward metrics:\n%shttps://reward.theskywirenetwork.net%s", colorBlue, colorReset))
		msg2(fmt.Sprintf("distribution notifications:\n%shttps://t.me/skywire_reward%s", colorBlue, colorReset))
	} else {
		msg2(fmt.Sprintf("reward eligibility rules:\n%shttps://github.com/skycoin/skywire/blob/develop/rewards/mainnet_rules.md%s", colorYellow, colorReset))
		msg2(fmt.Sprintf("set your skycoin reward address:\n%sskywire cli %sreward %s<skycoin-address>%s", colorCyan, colorYellow, colorGreen, colorReset))
	}

	msg2(fmt.Sprintf("support:\n%shttps://t.me/skywire%s", colorBlue, colorReset))

	if hypervisor && pubkey != "" {
		msg2("run the following command on OTHER NODES to set this one as the hypervisor:")
		cmdutil.Printf("%sskywire autoconfig %s%s%s\n", colorCyan, colorYellow, pubkey, colorReset)
		msg2(fmt.Sprintf("to see this text again run: %sskywire autoconfig%s", colorCyan, colorReset))
	}
}

func getLANIPs() []string {
	var ips []string
	local, err := netutil.LocalNetworkInterfaceIPs()
	if err != nil {
		return ips
	}
	for _, ip := range local {
		ips = append(ips, ip.String())
	}
	return ips
}

func msg2(msg string) {
	cmdutil.Printf("%s ->%s%s %s%s\n", colorCyan, colorReset, colorBold, msg, colorReset)
}

func msg3(msg string) {
	cmdutil.Printf("%s -->%s%s %s%s\n", colorBlue, colorReset, colorBold, msg, colorReset)
}

// isLoopbackHost reports whether a listen host serves this machine only.
// hypervisorUIHost reads the hypervisor's listen address: the host to open it
// at on this machine, and whether it listens on every interface or loopback only.
func hypervisorUIHost(addr string) (localHost string, allInterfaces, loopback bool) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = ""
	}
	ip := net.ParseIP(host)
	allInterfaces = host == "" || ip != nil && ip.IsUnspecified()
	loopback = isLoopbackHost(host)
	localHost = "127.0.0.1"
	if !allInterfaces && !loopback {
		localHost = host
	}
	return localHost, allInterfaces, loopback
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
