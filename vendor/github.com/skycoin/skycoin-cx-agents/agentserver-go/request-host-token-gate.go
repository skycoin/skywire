package agentserver

import (
	"crypto/subtle"
	"net"
	"net/http"
	"strings"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// gate refuses a request whose Host is not a loopback name or the listen
// name (DNS rebinding), whose Origin is neither the server itself nor in
// -allow-origin, or that has no valid bearer token on an API path.
type gate struct {
	server *server
	next   http.Handler
}

func hostLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (g *gate) hostAllowed(hostPort string) bool {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		host = hostPort
	}
	host = strings.Trim(host, "[]")
	return hostLoopback(host) || (g.server.listenHost != "" && host == g.server.listenHost)
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !g.hostAllowed(r.Host) {
		errorWrite(w, api.ErrorMake(api.CodeHostRefused, "host %q is not this server", r.Host))
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		if !g.server.allowOrigins[origin] {
			errorWrite(w, api.ErrorMake(api.CodeOriginRefused, "origin %q is not allowed", origin))
			return
		}
		header := w.Header()
		header.Set("Access-Control-Allow-Origin", origin)
		header.Set("Vary", "Origin")
		if r.Method == http.MethodOptions {
			header.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE")
			header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
				header.Set("Access-Control-Allow-Private-Network", "true")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/v1/") && !g.tokenValid(r) {
		errorWrite(w, api.ErrorMake(api.CodeTokenMissing, "no valid bearer token"))
		return
	}
	g.next.ServeHTTP(w, r)
}

// tokenValid accepts the API token on every API path. A run token is
// accepted only on the client paths of its own run.
func (g *gate) tokenValid(r *http.Request) bool {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || token == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(g.server.token)) == 1 {
		return true
	}
	return g.server.runTokenValid(r, token)
}
