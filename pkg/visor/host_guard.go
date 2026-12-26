// Package visor pkg/visor/host_guard.go c3-vis-core
package visor

import (
	"net"
	"net/http"
	"slices"
	"strings"
)

// localHostSuffixes end names that public DNS does not serve, so no website
// can have one.
var localHostSuffixes = []string{".localhost", ".local", ".lan", ".internal", ".home.arpa", ".dmsg", ".skynet"}

// hostGuard refuses a public domain name while no login protects the UI. A
// website can point its own name at this machine and then reads as same origin.
func (hv *Hypervisor) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hostLocal(r.Host) || !hv.useCsrf() || hv.hostAllowed(r.Host) ||
			(hv.c.EnableAuth && hv.users != nil && hv.users.AdminExists()) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "This hypervisor has no login, so it does not answer to the name "+hostName(r.Host)+".\n"+
			"Turn on the login and create an account, or add the name to hypervisor.allowed_hosts in the visor config.", http.StatusForbidden)
	})
}

// hostAllowed reports whether the operator named host in the config.
func (hv *Hypervisor) hostAllowed(host string) bool {
	host = hostName(host)
	configured := hostName(hv.c.HTTPAddr)
	return host == configured || slices.ContainsFunc(hv.c.AllowedHosts, func(allowed string) bool {
		return hostName(allowed) == host
	})
}

// hostLocal reports whether host is an IP address or a name that only exists on
// this machine, its network or the mesh.
func hostLocal(host string) bool {
	host = hostName(host)
	if !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return true
	}
	return slices.ContainsFunc(localHostSuffixes, func(suffix string) bool { return strings.HasSuffix(host, suffix) })
}

// hostName is a Host header without its port, brackets and final dot.
func hostName(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	return strings.ToLower(strings.TrimSuffix(host, "."))
}
