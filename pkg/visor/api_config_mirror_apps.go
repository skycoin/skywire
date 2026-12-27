// Package visor pkg/visor/api_config_mirror_apps.go c3-vis-core
package visor

import (
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// appArgMirror is an app argument that config gen takes from a skywire.conf variable.
type appArgMirror struct {
	app, arg, flag string
	value          func(args []string, arg string) string
}

// appArgMirrors leaves out the vpn-router passphrase, a secret that every user of the
// machine could read in skywire.conf.
var appArgMirrors = []appArgMirror{
	{skyenv.VPNServerName, "--whitelist", "vpnwl", visorconfig.AppArgValue},
	{skyenv.VPNServerName, "--secure", "secure", appArgBoolText},
	{skyenv.VPNServerName, "--netifc", "netifc", visorconfig.AppArgValue},
	{skyenv.VPNClientName, "--srv", "addvpn", visorconfig.AppArgValue},
	{skyenv.VPNClientName, "--killswitch", "killsw", appArgBoolText},
	{skyenv.SkysocksName, "--whitelist", "proxywl", visorconfig.AppArgValue},
	{skyenv.SkysocksClientName, "--srv", "proxyclientpk", visorconfig.AppArgValue},
	{skyenv.SkychatName, "--addr", "chataddr", visorconfig.AppArgValue},
	{skyenv.SkychatName, "--portless", "chatportless", appArgBoolText},
	{skyenv.SkychatName, "--pair-enable", "servechatpair", appArgBoolText},
	{skyenv.SkycoinWebName, "--port", "skycoinwebaddr", skycoinWebAddrText},
	{skyenv.SkycoinWebName, "--node-url", "skycoinwebnodes", appArgListText},
	{skyenv.SkycoinWebName, "--wallet-dir", "skycoinwebwallet", visorconfig.AppArgValue},
	{skyenv.SkycoinWebName, "--btc-electrum-url", "skycoinwebelectrum", visorconfig.AppArgValue},
	{skyenv.SkycoinDaemonName, "--enable-api-sets", "skycoindapi", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--lan-ifc", "vpnrouter-lan-ifc", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--subnet", "vpnrouter-subnet", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--wifi", "vpnrouter-wifi", appArgBoolText},
	{skyenv.VPNRouterName, "--ssid", "vpnrouter-ssid", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--band", "vpnrouter-band", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--channel", "vpnrouter-channel", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--country", "vpnrouter-country", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--open", "vpnrouter-open", appArgBoolText},
	{skyenv.VPNRouterName, "--mesh-gateway", "vpnrouter-mesh-gateway", appArgBoolText},
	{skyenv.VPNRouterName, "--mesh-gateway-cidr", "vpnrouter-mesh-gateway-cidr", visorconfig.AppArgValue},
	{skyenv.VPNRouterName, "--mesh-gateway-tls", "vpnrouter-mesh-gateway-tls", appArgBoolText},
}

func appArgBoolText(args []string, arg string) string {
	return strconv.FormatBool(visorconfig.AppArgBool(args, arg))
}

func appArgListText(args []string, arg string) string {
	return strings.Join(visorconfig.AppArgValues(args, arg), ",")
}

// skycoinWebAddrText joins --host and --port, which config gen makes from one variable.
func skycoinWebAddrText(args []string, _ string) string {
	if visorconfig.AppArgBool(args, "--no-listen") {
		return "none"
	}
	port := visorconfig.AppArgValue(args, "--port")
	if port == "" {
		return ""
	}
	return net.JoinHostPort(visorconfig.AppArgValue(args, "--host"), port)
}

// appArgsMirrored adds the mirrored arguments of every configured app to out.
func appArgsMirrored(c *visorconfig.V1, out map[string][2]string) {
	for _, m := range appArgMirrors {
		if app, ok := launcherApp(c, m.app); ok {
			out["launcher.apps["+m.app+"].args "+m.arg] = [2]string{m.flag, m.value(app.Args, m.arg)}
		}
	}
}

// markAppArgsSaved names the variables that hold a change of an app's arguments, and reports
// whether c is one. A regen keeps the other arguments, so none is marked as missing.
func markAppArgsSaved(c *visorapi.ConfigFieldChange) bool {
	name, ok := strings.CutPrefix(c.Path, "launcher.apps[")
	if !ok {
		return false
	}
	if name, ok = strings.CutSuffix(name, "].args"); !ok {
		return false
	}
	var before, after []string
	if json.Unmarshal(c.Old, &before) != nil || json.Unmarshal(c.New, &after) != nil {
		return true
	}
	var keys []string
	for _, m := range appArgMirrors {
		value := m.value(after, m.arg)
		if m.app != name || value == m.value(before, m.arg) {
			continue
		}
		if e, err := autoconfigcmd.EditFor(m.flag, value); err == nil && !slices.Contains(keys, e.Key) {
			keys = append(keys, e.Key)
		}
	}
	c.SkyenvKey = strings.Join(keys, ", ")
	return true
}
