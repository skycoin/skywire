// Package cliconfig cmd/skywire-cli/commands/config/declared_app_args.go c4-vis-cli
package cliconfig

import (
	"slices"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// declaredAppArgs puts the values declared in skywire.conf or by flag on top of the kept args
// of an app. built has the args of a new config. Without a declared value kept stays as it is.
func declaredAppArgs(name string, kept, built []string) []string {
	switch {
	case name == skyenv.SkychatName:
		if genValueDeclared("servechatpair", "SKYCHATPAIR") {
			kept = appArgsWithBool(kept, "--pair-enable", skychatPairEnable)
		}
		// An external skychat keeps its port, since only an internal one has another way in.
		if !externalApps && genValueDeclared("chatportless", "SKYCHATPORTLESS") {
			kept = appArgsWithBool(kept, "--portless", skychatPortless)
			if !skychatPortless && visorconfig.AppArgValue(kept, "--addr") == "" {
				kept = setFlag(kept, "--addr", skychatAddr)
			}
		}
	case name == skyenv.SkycoinWebName:
		if genValueDeclared("skycoinwebaddr", "SKYCOINWEBADDR") {
			noListen, port := slices.Contains(built, "--no-listen"), appArgValues(built, "--port")
			if noListen || len(port) > 0 {
				kept = appArgsWithBool(kept, "--no-listen", noListen)
				kept = appArgsWithValues(kept, "--host", appArgValues(built, "--host"))
				kept = appArgsWithValues(kept, "--port", port)
			}
		}
		if genValueDeclared("skycoinwebnodes", "SKYCOINWEBNODES") {
			kept = appArgsWithValues(kept, "--node-url", splitCSV(skycoinWebNodeURLs))
		}
		if genValueDeclared("skycoinwebwallet", "SKYCOINWEBWALLET") {
			kept = appArgsWithValues(kept, "--wallet-dir", []string{skycoinWebWalletDir})
		}
	case name == skyenv.VPNRouterName:
		kept = declaredVPNRouterArgs(kept)
	case name == skyenv.SkycoinDaemonName:
		if skycoinDaemonAPISets != "" && genValueDeclared("skycoindapi", "SKYCOIND_API_SETS") {
			kept = appArgsWithBool(kept, "--enable-all-api-sets", false)
			kept = appArgsWithValues(kept, "--enable-api-sets", []string{skycoinDaemonAPISets})
		}
	case strings.HasPrefix(name, skyenv.SkycoinDaemonName+"-"):
		if genValueDeclared("skycoindflags", "SKYCOIND_FLAGS") {
			// buildSkycoinDaemonApps has already refused flags that do not parse.
			if flags, err := splitDaemonFlags(skycoinDaemonFlags); err == nil {
				kept = appArgsWithFlags(kept, daemonFlagsRename(flags))
			}
		}
	}
	return kept
}

// declaredVPNRouterArgs is declaredAppArgs for the flags vpnRouterArgs writes.
func declaredVPNRouterArgs(kept []string) []string {
	channel := ""
	if vpnRouterChannel != 0 {
		channel = strconv.Itoa(vpnRouterChannel)
	}
	for _, v := range []struct{ flag, key, arg, value string }{
		{"vpnrouter-lan-ifc", "VPNROUTERLANIFC", "--lan-ifc", vpnRouterLanIfc},
		{"vpnrouter-subnet", "VPNROUTERSUBNET", "--subnet", vpnRouterSubnet},
		{"vpnrouter-ssid", "VPNROUTERSSID", "--ssid", vpnRouterSSID},
		{"vpnrouter-passphrase", "VPNROUTERPASSPHRASE", "--passphrase", vpnRouterPassphrase},
		{"vpnrouter-band", "VPNROUTERBAND", "--band", vpnRouterBand},
		{"vpnrouter-channel", "VPNROUTERCHANNEL", "--channel", channel},
		{"vpnrouter-country", "VPNROUTERCOUNTRY", "--country", vpnRouterCountry},
		{"vpnrouter-mesh-gateway-cidr", "VPNROUTERMESHGWCIDR", "--mesh-gateway-cidr", vpnRouterMeshGWCIDR},
	} {
		if genValueDeclared(v.flag, v.key) {
			kept = appArgsWithValues(kept, v.arg, []string{v.value})
		}
	}
	for _, b := range []struct {
		flag, key, arg string
		on             bool
	}{
		{"vpnrouter-wifi", "VPNROUTERWIFI", "--wifi", vpnRouterWifi},
		{"vpnrouter-open", "VPNROUTEROPEN", "--open", vpnRouterOpenWiFi},
		{"vpnrouter-mesh-gateway", "VPNROUTERMESHGW", "--mesh-gateway", vpnRouterMeshGW},
		{"vpnrouter-mesh-gateway-tls", "VPNROUTERMESHTLS", "--mesh-gateway-tls", vpnRouterMeshTLS},
	} {
		if genValueDeclared(b.flag, b.key) {
			kept = appArgsWithBool(kept, b.arg, b.on)
		}
	}
	return kept
}

// appArgsWithBool returns args with a bare flag, or without it. Args that have it already
// are returned as they are, so a regen that changes nothing keeps their order.
func appArgsWithBool(args []string, flag string, on bool) []string {
	if on && slices.Contains(args, flag) {
		return args
	}
	set, err := visorconfig.AppArgsSet(args, flag, on)
	if err != nil {
		return args
	}
	return set
}

// appArgsWithValues returns args with flag given once for each value that is not empty.
func appArgsWithValues(args []string, flag string, values []string) []string {
	values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "" })
	if slices.Equal(appArgValues(args, flag), values) {
		return args
	}
	if len(values) == 1 {
		if set, err := visorconfig.AppArgsSet(args, flag, values[0]); err == nil {
			return set
		}
	}
	out := appArgsWithout(args, flag)
	for _, v := range values {
		out = append(out, flag, v)
	}
	return out
}

// appArgsWithFlags returns args with flags at the end, in place of the same flags before.
func appArgsWithFlags(args, flags []string) []string {
	var names []string
	for _, f := range flags {
		if strings.HasPrefix(f, "-") {
			names = append(names, f)
		}
	}
	return append(appArgsWithout(args, names...), flags...)
}

// appArgFlag returns the flag name of an arg without dashes, and "" for a value.
func appArgFlag(arg string) string {
	if !strings.HasPrefix(arg, "-") {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	return name
}

// appArgsWithout returns a copy of args without the named flags and their values.
func appArgsWithout(args []string, flags ...string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		name := appArgFlag(args[i])
		if name == "" || !slices.ContainsFunc(flags, func(f string) bool { return appArgFlag(f) == name }) {
			out = append(out, args[i])
			continue
		}
		if !strings.Contains(args[i], "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++ // its value
		}
	}
	return out
}

// appArgValues returns every value given to a flag, in order.
func appArgValues(args []string, flag string) []string {
	var values []string
	for i := 0; i < len(args); i++ {
		if name := appArgFlag(args[i]); name == "" || name != appArgFlag(flag) {
			continue
		}
		if _, value, inline := strings.Cut(args[i], "="); inline {
			values = append(values, value)
		} else if i+1 < len(args) {
			i++
			values = append(values, args[i])
		}
	}
	return values
}

// appCommandWords returns the leading args before the first flag, such as "app vpn-client".
func appCommandWords(args []string) []string {
	if n := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") }); n >= 0 {
		return args[:n]
	}
	return args
}
