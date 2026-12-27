// Package visor pkg/visor/api_config_mirror.go c3-vis-core
package visor

import (
	"cmp"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	appspec "github.com/skycoin/skywire/pkg/app/appserver/spec"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// autoconfigFlagFor maps config paths to autoconfig flags, so runtime changes survive
// `skywire autoconfig` rebuilding the config from /etc/skywire.conf.
var autoconfigFlagFor = map[string]func(nv reflect.Value) (flag, value string){
	"is_public":                          boolFlag("public"),
	"log_level":                          stringFlag("loglvl"),
	"hypervisors":                        pkListFlag("hvpks"),
	"pty.whitelist":                      pkListFlag("dmsgpty-pks"),
	"routing.min_hops":                   uintFlag("min-hops"),
	"routing.calculate_routes":           boolFlag("calculate-routes"),
	"routing.mux_fec":                    boolFlag("mux-fec"),
	"flight_recorder":                    boolFlag("flight-recorder"),
	"hypervisor.ui_disable":              boolFlag("hv-ui-disable"),
	"reward_address":                     stringFlag("rewardaddr"),
	"hypervisor.enable":                  boolFlag("ishv"),
	"hypervisor.enable_auth":             boolFlag("hv-auth"),
	"dmsg_web.enable":                    boolFlag("dmsgweb"),
	"dmsg_web.proxy_addr":                stringFlag("dmsgweb-addr"),
	"dmsg_web.upstream_socks":            stringFlag("dmsgweb-upstream"),
	"skynet_web.enable":                  boolFlag("skynetweb"),
	"skymail_bridge.enable":              boolFlag("skymail-bridge"),
	"skynet_web.proxy_addr":              stringFlag("skynetweb-addr"),
	"skynet_web.upstream_socks":          stringFlag("skynetweb-upstream"),
	"memory_limit":                       stringFlag("memory-limit"),
	"transport.autoconnect.max_total":    intFlag("autoconn-max-total"),
	"transport.autoconnect.site_links":   optIntFlag("autoconn-site-links"),
	"transport.autoconnect.max_per_type": mapIntFlag("autoconn-max-per-type"),
	"transport.transport_port":           intFlag("transport-port"),
	"transport.public_autoconnect": func(nv reflect.Value) (string, string) {
		return "disable-public-autoconn", strconv.FormatBool(!nv.Bool())
	},
	"transport.stcpr_port":                      intFlag("stcpr"),
	"transport.sudph_port":                      intFlag("sudph"),
	"transport.ar_transport_limit":              intFlag("ar-transport-limit"),
	"transport.no_direct_transports":            boolFlag("no-direct-transports"),
	"pty.allow_rpc_exec":                        boolFlag("pty-rpc-exec"),
	"launcher.bin_path":                         stringFlag("binpath"),
	"launcher.display_node_ip":                  boolFlag("publicip"),
	"hypervisor.http_addr":                      stringFlag("hvaddr"),
	"hypervisor.desk_addr":                      stringFlag("hvdeskaddr"),
	"hypervisor.enable_pk_endpoint":             boolFlag("pk-endpoint"),
	"hypervisor.lan_dmsg_server.port":           intFlag("lan-dmsg-port"),
	"hypervisor.lan_dmsg_server.public_address": stringFlag("lan-dmsg-public"),
	"public_visor.max_transports":               intFlag("maxtransports"),
	"public_visor.registration_timeout":         durationFlag("regtimeout"),
	"shutdown_timeout":                          durationFlag("timeout"),
	"stun_servers":                              stringListFlag("stun"),
	"alerts.email_to":                           stringListFlag("alert-email"),
	"wisp.upstream_socks":                       stringFlag("wisp-socks"),
	"dmsg.server.enabled":                       boolFlag("dmsg-server"),
	"dmsg.server.public_address":                stringFlag("dmsg-server-public"),
	"dmsg.local_relay.tcp_address":              stringFlag("dmsg-relay-addr"),
	"dmsg.local_relay.allowed_keys":             pkListFlag("dmsg-relay-keys"),
	"dmsg.local_relay.enabled": func(nv reflect.Value) (string, string) {
		off := nv.Kind() == reflect.Pointer && !nv.IsNil() && !nv.Elem().Bool()
		return "no-dmsg-relay", strconv.FormatBool(off)
	},
}

// appAutostartFlags are the apps whose autostart config gen takes from a
// skywire.conf variable whenever that variable is set (declaredAutostarts).
var appAutostartFlags = map[string]string{
	"skychat":         "skychat",
	"skysocks":        "proxyserver",
	"skysocks-client": "startproxyclient",
	"vpn-server":      "vpnserver",
	"vpn-router":      "vpnrouter",
	"skycoin-web":     "skycoinweb",
	"skycoin-daemon":  "skycoind",
}

// appUserFlags are the apps whose account config gen takes from a
// skywire.conf variable.
var appUserFlags = map[string]string{
	"skycoin-web":    "skycoinwebuser",
	"skycoin-daemon": "skycoindUSER",
}

// mirrorGetters cover mirrored settings the json path walk cannot read.
var mirrorGetters = map[string]func(c *visorconfig.V1) (flag, value string, ok bool){
	"dmsg.sessions_count": func(c *visorconfig.V1) (string, string, bool) {
		if c.Dmsg == nil {
			return "", "", false
		}
		return "minsess", strconv.Itoa(c.Dmsg.Primary().SessionsCount), true
	},
	"routing.policy_per_dial": func(c *visorconfig.V1) (string, string, bool) {
		// An inline script has several lines, which a skywire.conf variable cannot hold.
		if c.Routing == nil || strings.Contains(c.Routing.PolicyPerDial, "\n") {
			return "", "", false
		}
		return "policy", c.Routing.PolicyPerDial, true
	},
	"resolvers": func(c *visorconfig.V1) (string, string, bool) {
		if len(c.Resolvers) == 0 {
			return "", "", false
		}
		return "resolvers", visorconfig.FormatResolverSpecs(c.Resolvers), true
	},
	"transport.ws_table": func(c *visorconfig.V1) (string, string, bool) {
		if c.Transport == nil {
			return "", "", false
		}
		var peers []string
		for _, pt := range c.PersistentTransports {
			if url, ok := c.Transport.WSTable[pt.PK]; ok && pt.NetType == tptypes.WS {
				peers = append(peers, pt.PK.String()+"@"+url)
			}
		}
		return "ws-peer", strings.Join(peers, ","), true
	},
}

// launcherApp is the named app's config, and whether the config has it.
func launcherApp(c *visorconfig.V1, name string) (appspec.AppConfig, bool) {
	if c.Launcher == nil {
		return appspec.AppConfig{}, false
	}
	for _, app := range c.Launcher.Apps {
		if app.Name == name {
			return app, true
		}
	}
	return appspec.AppConfig{}, false
}

func durationFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) {
		if nv.Int() == 0 {
			return flag, ""
		}
		return flag, time.Duration(nv.Int()).String()
	}
}

// stringListFlag writes a []string as the comma separated list autoconfig reads.
func stringListFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) {
		s, _ := nv.Interface().([]string) //nolint:errcheck
		return flag, strings.Join(s, ",")
	}
}

func boolFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) { return flag, strconv.FormatBool(nv.Bool()) }
}

func stringFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) { return flag, nv.String() }
}

func uintFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) { return flag, strconv.FormatUint(nv.Uint(), 10) }
}

func intFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) {
		if nv.CanUint() {
			return flag, strconv.FormatUint(nv.Uint(), 10)
		}
		return flag, strconv.FormatInt(nv.Int(), 10)
	}
}

// optIntFlag gives an empty value for an unset *int, which unsets the variable.
func optIntFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) {
		if nv.Kind() != reflect.Pointer || nv.IsNil() {
			return flag, ""
		}
		return flag, strconv.FormatInt(nv.Elem().Int(), 10)
	}
}

// mapIntFlag writes a map[string]int as sorted key=count pairs.
func mapIntFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) {
		m, _ := nv.Interface().(map[string]int) //nolint:errcheck
		pairs := make([]string, 0, len(m))
		for k, n := range m {
			pairs = append(pairs, k+"="+strconv.Itoa(n))
		}
		slices.Sort(pairs)
		return flag, strings.Join(pairs, ",")
	}
}

func pkListFlag(flag string) func(reflect.Value) (string, string) {
	return func(nv reflect.Value) (string, string) {
		pks, _ := nv.Interface().([]cipher.PubKey) //nolint:errcheck
		return flag, joinPKs(pks)
	}
}

func joinPKs(pks []cipher.PubKey) string {
	s := make([]string, 0, len(pks))
	for _, pk := range pks {
		s = append(s, pk.String())
	}
	return strings.Join(s, ",")
}

// skyenvManaged reports the skywire.conf this visor's config was generated
// from, or "" when it was not generated from one.
func (v *Visor) skyenvManaged() string {
	if v.conf == nil || v.conf.Skyenv == "" {
		return ""
	}
	if _, err := os.Stat(v.conf.Skyenv); err != nil {
		v.log.WithError(err).WithField("path", v.conf.Skyenv).
			Warn("the skywire.conf this config was generated from is gone; live changes are not saved to it")
		return ""
	}
	return v.conf.Skyenv
}

// mirrorToSkyenv writes flag values into skywire.conf when autoconfig manages the config. A
// failure is only logged.
func (v *Visor) mirrorToSkyenv(flags [][2]string) {
	path := v.skyenvManaged()
	if path == "" || len(flags) == 0 {
		return
	}
	edits := make([]skyenvfile.Edit, 0, len(flags))
	for _, f := range flags {
		e, err := autoconfigcmd.EditFor(f[0], f[1])
		if err != nil {
			v.log.WithError(err).Warn("could not save a live change to skywire.conf; the next autoconfig run may undo it")
			continue
		}
		edits = append(edits, e)
	}
	if err := skyenvfile.Update(path, edits); err != nil {
		names := make([]string, 0, len(edits))
		for _, e := range edits {
			names = append(names, e.Key)
		}
		v.log.WithError(err).WithField("path", path).WithField("settings", names).
			Warn("could not save live changes to skywire.conf; the next autoconfig run will undo them")
	}
}

// watchSkyenv records the mirrored settings as generated, then after each
// config write saves the ones that changed to skywire.conf.
func (v *Visor) watchSkyenv() {
	if v.conf == nil {
		return
	}
	v.skyenvSeen = v.mirroredValues()
	v.conf.SetAfterFlush(v.mirrorChanges)
}

// mirrorChanges saves every mirrored setting that changed since the last save.
func (v *Visor) mirrorChanges() {
	v.skyenvMu.Lock()
	defer v.skyenvMu.Unlock()
	now := v.mirroredValues()
	var flags [][2]string
	for path, fv := range now {
		if v.skyenvSeen[path] != fv {
			flags = append(flags, fv)
		}
	}
	v.skyenvSeen = now
	slices.SortFunc(flags, func(a, b [2]string) int {
		return cmp.Compare(a[0], b[0])
	})
	v.mirrorToSkyenv(flags)
}

// markSkyenvSaved notes for each change which skywire.conf variable holds it, or
// that none does, so the caller knows what the next autoconfig run keeps.
func (v *Visor) markSkyenvSaved(changes []visorapi.ConfigFieldChange) {
	if v.skyenvManaged() == "" {
		return
	}
	values := v.mirroredValues()
	for i, c := range changes {
		if markAppArgsSaved(&changes[i]) {
			continue
		}
		fv, ok := values[c.Path]
		if !ok {
			if at := strings.LastIndexAny(c.Path, ".["); at > 0 {
				fv, ok = values[c.Path[:at]]
			}
		}
		if !ok {
			changes[i].SkyenvMissing = true
			continue
		}
		if e, err := autoconfigcmd.EditFor(fv[0], fv[1]); err == nil {
			changes[i].SkyenvKey = e.Key
		}
	}
}

// mirroredValues returns every mirrored flag and value. An absent block counts as zero, so
// removing it is saved too.
func (v *Visor) mirroredValues() map[string][2]string {
	root := reflect.ValueOf(v.conf).Elem()
	out := make(map[string][2]string, len(autoconfigFlagFor))
	for path, flagFor := range autoconfigFlagFor {
		var nv reflect.Value
		if tgt, err := resolveConfigTarget(root, path); err == nil {
			nv = tgt.get()
		} else if t := configFieldType(root.Type(), path); t != nil {
			nv = reflect.Zero(t)
		} else {
			continue
		}
		flag, val := flagFor(nv)
		out[path] = [2]string{flag, val}
	}
	for path, get := range mirrorGetters {
		if flag, val, ok := get(v.conf); ok {
			out[path] = [2]string{flag, val}
		}
	}
	for name, flag := range appAutostartFlags {
		if app, ok := launcherApp(v.conf, name); ok {
			out["launcher.apps["+name+"].auto_start"] = [2]string{flag, strconv.FormatBool(app.AutoStart)}
		}
	}
	for name, flag := range appUserFlags {
		if app, ok := launcherApp(v.conf, name); ok {
			out["launcher.apps["+name+"].user"] = [2]string{flag, app.User}
		}
	}
	appArgsMirrored(v.conf, out)
	return out
}

// configFieldType walks a dotted path of json names through struct types.
func configFieldType(t reflect.Type, path string) reflect.Type {
	for name := range strings.SplitSeq(path, ".") {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return nil
		}
		f, ok := structFieldByJSONName(t, name)
		if !ok {
			return nil
		}
		t = f.Type
	}
	return t
}

func structFieldByJSONName(t reflect.Type, name string) (reflect.StructField, bool) {
	for f := range t.Fields() {
		if f.Anonymous && f.Tag.Get("json") == "" {
			et := f.Type
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() != reflect.Struct {
				continue
			}
			if sf, ok := structFieldByJSONName(et, name); ok {
				return sf, true
			}
			continue
		}
		if tag, _, _ := strings.Cut(f.Tag.Get("json"), ","); tag == name {
			return f, true
		}
	}
	return reflect.StructField{}, false
}
