// Package visor pkg/visor/page_guards.go c3-vis-core
package visor

import (
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/httputil"
)

const loginBodyMax = 64 << 10

// loginLimit slows password guesses. It also caps the bodies that anyone may
// send before a login.
func loginLimit() httputil.Middleware {
	attempts := httputil.RateLimit(20, time.Minute, httputil.KeyByRemoteAddr)
	return func(next http.Handler) http.Handler {
		limited := httputil.LimitBody(loginBodyMax)(attempts(next))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || strings.HasSuffix(r.URL.Path, "/logout") {
				next.ServeHTTP(w, r)
				return
			}
			limited.ServeHTTP(w, r)
		})
	}
}

// frameGuard keeps another website from showing the UI in a frame, where it
// could trick the user into clicks. Mesh names stay usable in a desk window.
func frameGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := hostName(r.Host)
		mesh := strings.HasSuffix(host, ".skynet") || strings.HasSuffix(host, ".dmsg")
		switch r.Header.Get("Sec-Fetch-Dest") {
		case "iframe", "frame", "embed", "object":
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" && !mesh {
				http.Error(w, "This page does not open inside another website.", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// localPagesGuard keeps websites away from a server on this machine that has no
// login. They could reach it with a name that points here, or post blindly.
func localPagesGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostLocal(r.Host) || checkCrossOrigin(r) != nil {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// appArgsShown is what the network map needs of an app's arguments, the server
// it uses. The others can hold passwords and tokens.
func appArgsShown(args []string) []string {
	for i, arg := range args {
		if arg == "--srv" && i+1 < len(args) {
			return []string{arg, args[i+1]}
		}
	}
	return nil
}
