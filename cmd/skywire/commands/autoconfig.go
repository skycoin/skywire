// Package commands cmd/skywire/commands/autoconfig.go c4-vis-cli
//
// `skywire autoconfig` regenerates the config and restarts the service, driven by the
// SKYENV file (default /etc/skywire.conf). PKGENV, USRENV and OUTPUT set paths.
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

// systemdDropIn is the User=/Group= override. Editing the packaged unit instead would be
// overwritten on upgrade.
const systemdDropIn = "/etc/systemd/system/skywire.service.d/skywire-user.conf"

// deploymentDropIn sets SKYDEPLOY on the visor unit.
var deploymentDropIn = "/etc/systemd/system/skywire.service.d/skywire-deployment.conf"

// autoconfigVals holds the flag values, bound by the autoconfigcmd factory.
var autoconfigVals autoconfigcmd.Values

func init() {
	autoconfigCmd = autoconfigcmd.New(&autoconfigVals)
	// Hide the factory's command from top-level help. Package installs run it.
	autoconfigCmd.Hidden = true
	autoconfigCmd.Run = autoconfigRun
	help := autoconfigCmd.HelpFunc()
	autoconfigCmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		showSkyenvDefaults(c)
		help(c, args)
	})
	RootCmd.AddCommand(autoconfigCmd)
}

// showSkyenvDefaults shows the skywire.conf values as flag defaults in --help only. Only
// passed flags are written.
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

// collectSkyenvEdits lists edits for only the passed flags. The flag to SKYENV mapping is
// autoconfigcmd.EnvMap(), shared with the WASM install page.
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

// resolvedConfig holds what is derived from the skyenv file once, so all steps agree on
// paths and unit.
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
	// outputSet means ${OUTPUT} chose configPath, so generateConfig passes -o instead of -p
	// or -u.
	outputSet bool
	// skyenvMissing means SKYENV names a nonexistent file, which would silently fall back to
	// all flag defaults.
	skyenvMissing bool
}

// autoconfigCmd is built in init() by the autoconfigcmd factory, sharing flags with WASM
// consumers. This file only adds Hidden and Run.
var autoconfigCmd *cobra.Command

// autoconfigRun is the Run function of autoconfigCmd.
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

	// Create the SKYENV file from the template only if absent, never overwriting, since flag
	// edits need an existing file. Failure is not fatal.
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

	// Apply flag edits to skywire.conf first, so the later `config gen` reads them on this
	// same run.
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

	// Stop on a missing SKYENV file, or a config of flag defaults (no SK, no hypervisors)
	// would overwrite the operator's.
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

	// As root in PKGENV mode, sync the drop-in with SKYWIRE_USER, removing it when unset, so
	// a stale User= cannot break the service.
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
			// With SKYWIRE_USER unset, remove any stale drop-in. Silent if there is none.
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

	// SKYBIAN auto-start for Linux appliances, PKGENV mode only. Windows operators run
	// `skywire visor` themselves for now.
	if runtime.GOOS == "linux" && !resolved.useUserUnit && cmdutil.Getenv("SKYBIAN") == "true" {
		msg3("Enabling skywire service and starting...")
		systemctlRun("enable", "--now", "skywire.service")
	}

	restartOrPrompt(resolved)

	// Read the key from the new config, not `cli visor pk`, which would race a restarting
	// visor's RPC.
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
		// Take the UI port from config, since defaults differ (js uses :8001) and it may be
		// overridden.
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

	// No-op natively (restartOrPrompt already restarted). On js/wasm there is no init system,
	// so this becomes the foreground visor.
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

// resolveConfig reads the skyenv file into concrete paths and units, falling back to
// PKGENV for root when the file is silent.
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
		// Make an explicit SKYENV absolute for the `config gen` subprocess and record a miss so
		// the caller fails loudly.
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

	// With neither PKGENV nor USRENV set, root means package mode, else user mode, matching
	// `config gen`.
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

	// ${OUTPUT} overrides the mode path. A relative one resolves against the cwd, not the
	// skyenv dir, to agree with `config gen -o`.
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

// generateConfig runs `cli config gen`, passing -p/-u from r. Without them a subprocess
// may write to the cwd, leaving the real config stale.
func generateConfig(r resolvedConfig, hvArg string, edits []skyenvEdit) error {
	args, printableArgs := buildGenArgs(r, hvArg, edits)

	envPrefix := ""
	if r.skyenvPath != "" {
		envPrefix = fmt.Sprintf("SKYENV=%s ", r.skyenvPath)
	}
	msg3(fmt.Sprintf("Generating skywire config with command:\n  %s%sskywire %s%s", colorCyan, envPrefix, strings.Join(printableArgs, " "), colorReset))

	return execConfigGen(r, args)
}

// buildGenArgs assembles the `config gen` args, returning (passed, shown), separate so
// the flag choices are testable without a subprocess.
func buildGenArgs(r resolvedConfig, hvArg string, edits []skyenvEdit) (args, printableArgs []string) {
	// printableArgs is the line shown to copy-paste. It omits -w so a rerun shows full debug
	// logs.
	printableArgs = []string{"cli", "config", "gen", "-r"}

	// Pass -w to suppress the JSON dump, which would echo the SK on shared terminals.
	args = []string{"cli", "config", "gen", "-r", "-w"}

	// Pin the path with -o for ${OUTPUT}, without -p/-u as -u forces the hypervisor on.
	// Otherwise pin the mode, or gen writes to a cwd-relative path.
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
		// New installs enable the local hypervisor. Existing configs keep theirs, or regen would
		// silently drop a UI enabled only by this default.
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

	// Platform gen args (js adds --nofetch, since the services URL is unreachable
	// cross-origin).
	extra := extraGenArgs()
	args = append(args, extra...)
	printableArgs = append(printableArgs, extra...)

	// Pass each SKYENV edit as a gen flag too, since the browser build re-enters gen in
	// process after the file defaults were already read.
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
	// The drop-in dir and file are world-readable on purpose, so operators can inspect them.
	if err := os.MkdirAll(filepath.Dir(systemdDropIn), 0o755); err != nil { //nolint:gosec
		return err
	}
	return pathutil.FileReplace(systemdDropIn, []byte(content), 0o644)
}

// chownInstall chowns the install path to the user, warning if the user does not exist.
// On Windows it is a no-op returning nil.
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
	// The root is our own install path, so symlink TOCTOU is not a realistic threat.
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

// hypervisorUIHost returns the host to open the hypervisor at from a listen address, and
// whether it listens on all interfaces or loopback only.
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
