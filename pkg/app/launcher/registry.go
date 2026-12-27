// Package launcher pkg/app/launcher/registry.go c2-vis-appsvc
package launcher

import (
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/app/appcommon"
)

// AppFunc is an alias for the app function type defined in appcommon.
type AppFunc = appcommon.AppFunc

var (
	appRegistryMu sync.Mutex
	appRegistry   = make(map[string]AppFunc)
)

// RegisterApp registers an app func by name. It is mutex-guarded because module inits run
// concurrently, and overwrites because Resume registers again.
func RegisterApp(name string, fn AppFunc) {
	appRegistryMu.Lock()
	defer appRegistryMu.Unlock()
	appRegistry[name] = fn
}

// GetApp returns the app function for the given name, or nil if not found.
func GetApp(name string) (AppFunc, bool) {
	appRegistryMu.Lock()
	defer appRegistryMu.Unlock()
	fn, ok := appRegistry[name]
	return fn, ok
}

// RegisteredApps returns the sorted names of every app registered in this process.
func RegisteredApps() []string {
	appRegistryMu.Lock()
	names := make([]string, 0, len(appRegistry))
	for name := range appRegistry {
		names = append(names, name)
	}
	appRegistryMu.Unlock()
	slices.Sort(names)
	return names
}

// App kinds reported by the catalog.
const (
	KindServer   = "server"
	KindClient   = "client"
	KindService  = "service"
	KindExternal = "external"
)

// AppInfo is the static catalog metadata for a registered app.
type AppInfo struct {
	Kind          string
	Description   string
	MultiInstance bool
}

var appInfo = map[string]AppInfo{
	"pty":             {KindService, "Remote shell and file access over dmsg for whitelisted keys.", false},
	"skychat":         {KindService, "Peer to peer chat over skywire.", false},
	"skynet":          {KindServer, "Port forwarding server that exposes local ports over skynet.", false},
	"skynet-client":   {KindClient, "Port forwarding client that reaches a remote skynet server.", true},
	"skysocks":        {KindServer, "SOCKS5 proxy exit for other visors.", false},
	"skysocks-client": {KindClient, "SOCKS5 proxy client that routes through a remote skysocks exit.", true},
	"vpn-server":      {KindServer, "VPN exit for other visors.", false},
	"vpn-client":      {KindClient, "VPN client that tunnels this host through a remote vpn-server.", false},
	"vpn-router":      {KindService, "Shares the vpn-client tunnel with LAN or WiFi clients.", false},
	"cx":              {KindService, "Runs a CX program in the visor. Its args are [cx flags] <file.cx>.", true},
	"cx-agent":        {KindService, "Runs cx-agent, the coding agent written in CX, in the visor. Its args are [cx flags] ++name=value.", true},
	"agent-server":    {KindService, "Runs agent-server, the cx-agent server and its web GUI, in the visor. Its args are agent-server flags.", false},
	"cx-tetris":       {KindService, "Plays a two player Tetris match with the cx-tetris of another visor. Its args are ++match=host or ++match=guest.", true},
	"skydns":          {KindService, "Resolves .dmsg and .skynet names for every app on this device.", false},
	"skycoin-web":     {KindService, "Skycoin thin client web wallet.", false},
	"skydex-market":   {KindServer, "Decentralized exchange market backend.", false},
	"skydex-client":   {KindClient, "Decentralized exchange trading UI.", true},
	"skymail":         {KindService, "Mailbox that sends and receives mail over skywire.", false},
	"dmsgweb":         {KindService, "SOCKS5 proxy that resolves .dmsg names.", false},
	"skynetweb":       {KindService, "SOCKS5 proxy that resolves .skynet names.", false},
}

// AppMetadata returns the catalog metadata for name. Each entry of the
// visor's resolvers config registers as resolver-<name>.
func AppMetadata(name string) (AppInfo, bool) {
	if info, ok := appInfo[name]; ok {
		return info, true
	}
	if strings.HasPrefix(name, "resolver-") {
		return AppInfo{KindService, "Resolving proxy from the visor's resolvers config.", false}, true
	}
	return AppInfo{}, false
}

// httpHandlers holds in-process apps' HTTP handlers by name, served with no loopback
// dial. A missing entry means the app runs in another process.
var (
	httpHandlersMu sync.RWMutex
	httpHandlers   = make(map[string]*httpHandlerEntry)
)

// httpHandlerEntry tells one registration from the next. Comparing the handlers would
// panic on an http.HandlerFunc.
type httpHandlerEntry struct{ handler http.Handler }

// RegisterHTTPHandler publishes an internal app's HTTP handler, overwriting any previous
// one. remove takes back this registration only, so a late stop spares a restarted app.
func RegisterHTTPHandler(name string, h http.Handler) (remove func()) {
	entry := &httpHandlerEntry{handler: h}
	httpHandlersMu.Lock()
	defer httpHandlersMu.Unlock()
	httpHandlers[name] = entry
	return func() {
		httpHandlersMu.Lock()
		defer httpHandlersMu.Unlock()
		if httpHandlers[name] == entry {
			delete(httpHandlers, name)
		}
	}
}

// GetHTTPHandler returns the in-process HTTP handler an internal app published,
// or nil if none is registered (the app runs externally on its own port).
func GetHTTPHandler(name string) http.Handler {
	httpHandlersMu.RLock()
	defer httpHandlersMu.RUnlock()
	if entry := httpHandlers[name]; entry != nil {
		return entry.handler
	}
	return nil
}

var (
	appFlagsMu sync.Mutex
	appFlags   = make(map[string]*pflag.FlagSet)
)

// RegisterAppFlags publishes the flag set an in-process app parses, so the
// visor can describe the app's settings without running its --help.
func RegisterAppFlags(name string, fs *pflag.FlagSet) {
	appFlagsMu.Lock()
	defer appFlagsMu.Unlock()
	appFlags[name] = fs
}

// VisitAppFlags calls fn for each flag of name, sorted, and reports whether name has
// flags. It holds the lock because VisitAll sorts lazily.
func VisitAppFlags(name string, fn func(*pflag.Flag)) bool {
	appFlagsMu.Lock()
	defer appFlagsMu.Unlock()
	fs, ok := appFlags[name]
	if !ok || fs == nil {
		return false
	}
	fs.VisitAll(fn)
	return true
}
