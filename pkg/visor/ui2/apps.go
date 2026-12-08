// Package ui2 pkg/visor/ui2/apps.go c3-vis-core
package ui2

import (
	"net"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
)

// App is one row of the apps tab.
type App struct {
	Name         string
	Status       int
	Detail       string
	Port         string
	AutoStart    bool
	OTP          string
	Args         string
	Env          string
	LauncherMode string
	// Link opens the app's own web UI, empty for an app without one.
	Link string
}

// Running reports whether the app is up or coming up, as the Angular list
// tells start from stop.
func (a App) Running() bool { return a.Status == 1 || a.Status == 3 }

// Apps is the apps tab: the official apps and the rest, as the Angular tab
// splits them.
type Apps struct {
	PK       string
	Official []App
	Other    []App
	Err      string
	// Open is the app whose settings panel is shown.
	Open string
	// Filtered is set when a filter hid some apps.
	Filtered bool
}

// officialApps follows node-apps-list.component.ts. Multi-instance names such
// as skysocks-client-2 belong to their family.
var officialApps = []string{
	"skychat", "skysocks", "skysocks-client", "vpn-client", "vpn-server",
	"skycoin-daemon", "skycoin-web", "skydex-market", "skydex-client",
}

func isOfficial(name string) bool {
	for _, o := range officialApps {
		if name == o || strings.HasPrefix(name, o+"-") {
			return true
		}
	}
	return false
}

// AppRemovable reports whether the list offers to remove the entry. The CLI
// removes any entry, but an app the visor ships (pty, skydns, vpn-router and
// the rest of the launcher catalog) is the visor's own, so only numbered
// instances such as skynet-client-1022 and apps the operator added get it.
func AppRemovable(name string) bool {
	if slices.Contains(officialApps, name) {
		return false
	}
	_, builtIn := launcher.AppMetadata(name)
	return !builtIn
}

// AppsOf sorts the visor's apps into the two lists, by name. nodeIP is the
// visor's address for the app links, empty when unknown.
func AppsOf(pk, nodeIP string, states []*appserver.AppState) Apps {
	a := Apps{PK: pk}
	for _, s := range states {
		if s == nil {
			continue
		}
		row := App{
			Name:         s.Name,
			Status:       int(s.Status),
			Detail:       s.DetailedStatus,
			AutoStart:    s.AutoStart,
			OTP:          s.OTP,
			Args:         ArgsString(s.Args),
			Env:          strings.Join(s.Env, "\n"),
			LauncherMode: s.LauncherMode,
			Link:         AppLink(pk, nodeIP, s),
		}
		if s.Port != 0 {
			row.Port = strconv.Itoa(int(s.Port))
		}
		if isOfficial(s.Name) {
			a.Official = append(a.Official, row)
		} else {
			a.Other = append(a.Other, row)
		}
	}
	for _, l := range [][]App{a.Official, a.Other} {
		sort.Slice(l, func(i, j int) bool { return l[i].Name < l[j].Name })
	}
	return a
}

// Find is the app named name.
func (a Apps) Find(name string) (App, bool) {
	for _, l := range [][]App{a.Official, a.Other} {
		for _, x := range l {
			if x.Name == name {
				return x, true
			}
		}
	}
	return App{}, false
}

// ArgsString joins args into one shell-like line, quoting the ones with
// spaces or quotes, as app-settings.component.ts does.
func ArgsString(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t\"'") {
			a = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// EnvLines is the non-blank lines of the environment textarea.
func EnvLines(s string) []string {
	out := []string{}
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (a Apps) url(rest string) string { return VisorURL(a.PK, "apps") + rest }

// oobAttrs marks an element as an out of band swap when oob is set.
func oobAttrs(oob bool) templ.Attributes {
	if oob {
		return templ.Attributes{"hx-swap-oob": "true"}
	}
	return templ.Attributes{}
}

// AppFilter is the apps list filter, as the Angular filter dialog: name,
// port, state ("running" or "stopped") and autostart ("on" or "off").
type AppFilter struct {
	Name, Port, State, Auto string
}

// AppFilterOf reads the filter from a form.
func AppFilterOf(get func(string) string) AppFilter {
	return AppFilter{Name: strings.TrimSpace(get("f_name")), Port: strings.TrimSpace(get("f_port")), State: get("f_state"), Auto: get("f_auto")}
}

func (f AppFilter) keep(x App) bool {
	switch {
	case f.Name != "" && !strings.Contains(strings.ToLower(x.Name), strings.ToLower(f.Name)):
		return false
	case f.Port != "" && !strings.Contains(x.Port, f.Port):
		return false
	case f.State == "running" && !x.Running():
		return false
	case f.State == "stopped" && x.Running():
		return false
	case f.Auto == "on" && !x.AutoStart:
		return false
	case f.Auto == "off" && x.AutoStart:
		return false
	}
	return true
}

// Filter keeps the apps f matches.
func (a Apps) Filter(f AppFilter) Apps {
	pick := func(l []App) []App {
		var out []App
		for _, x := range l {
			if f.keep(x) {
				out = append(out, x)
			} else {
				a.Filtered = true
			}
		}
		return out
	}
	a.Official, a.Other = pick(a.Official), pick(a.Other)
	return a
}

// AppLink is the address of an app's own web UI, as getLink in
// node-apps-list.component.ts, or empty for an app without one. nodeIP is
// the visor's address, used for an app that binds all interfaces.
func AppLink(pk, nodeIP string, s *appserver.AppState) string {
	up := s.Status == appserver.AppStatusRunning || s.Status == appserver.AppStatusStarting
	switch {
	case s.Binary == "agent-server":
		return appLinkAgentServer(s)
	case s.Name == "vpn-client":
		return VisorURL(pk, "vpn")
	case !up:
		return ""
	case s.Name == "skychat":
		if appFlagSet(s.Args, "portless") {
			return VisorURL(pk, "chat")
		}
		return appLinkHTTP(appFlag(s.Args, "127.0.0.1:8001", "addr"), nodeIP)
	case s.Name == "skydex-market":
		return appLinkHTTP(appFlag(s.Args, ":8050", "addr"), nodeIP)
	case s.Name == "skydex-client":
		return appLinkHTTP(appFlag(s.Args, ":8051", "addr"), nodeIP)
	case s.Name == "skycoin-web":
		// Flags and defaults of vendor/github.com/skycoin/skycoin/cmd/skycoin-web/commands/root.go.
		if appFlagSet(s.Args, "no-listen") {
			return VisorURL(pk, "wallet")
		}
		return appLinkHTTP(net.JoinHostPort(appFlag(s.Args, "127.0.0.1", "host", "H"), appFlag(s.Args, "8001", "port", "p")), nodeIP)
	case !isOfficial(s.Name):
		if u, err := url.Parse(appFlag(s.Args, "", "url")); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			return u.String()
		}
	}
	return ""
}

// appLinkAgentServer is the web UI of a running agent-server app, the
// in-process app of cmd/cx/commands, with its GUI token, which the app
// publishes as its OTP. The UI listens on -listen, 127.0.0.1:18090 unless
// the args say otherwise, so the link works from the visor's own host.
func appLinkAgentServer(s *appserver.AppState) string {
	if s.OTP == "" || s.Status != appserver.AppStatusRunning {
		return ""
	}
	link := appLinkHTTP(appFlag(s.Args, "127.0.0.1:18090", "listen"), "")
	if link == "" {
		return ""
	}
	return link + "/#token=" + url.QueryEscape(s.OTP)
}

// appLinkHTTP is the http address of a listener on addr. A listener on all
// interfaces is reached at nodeIP when it is known, else at 127.0.0.1.
func appLinkHTTP(addr, nodeIP string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return ""
	}
	if ip := net.ParseIP(host); host == "" || host == "*" || (ip != nil && ip.IsUnspecified()) {
		host = nodeIP
		if host == "" {
			host = "127.0.0.1"
		}
	}
	return "http://" + net.JoinHostPort(host, port)
}

// appFlag is the value of the last flag in args with one of names, given as
// -name value, --name value or with =, or def when there is none.
func appFlag(args []string, def string, names ...string) string {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, value, found := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !slices.Contains(names, name) {
			continue
		}
		if !found {
			if i+1 >= len(args) {
				continue
			}
			value = args[i+1]
		}
		def = strings.TrimSpace(value)
	}
	return def
}

// appFlagSet reports whether args set the boolean flag name.
func appFlagSet(args []string, name string) bool {
	for _, a := range args {
		if n, v, found := strings.Cut(strings.TrimLeft(a, "-"), "="); strings.HasPrefix(a, "-") && n == name {
			return !found || v == "true" || v == "1"
		}
	}
	return false
}
