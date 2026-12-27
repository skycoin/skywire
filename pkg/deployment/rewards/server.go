// Package rewards pkg/deployment/rewards/server.go c3-app-rewards
package rewards

import (
	"net"
	"net/http"
	"slices"

	"github.com/skycoin/skywire/pkg/cipher"
)

// WhitelistAuth returns middleware that checks the remote dmsg/skynet PK against the
// whitelist. It is exported so the visor can use it.
func WhitelistAuth(wlkeys []cipher.PubKey) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !Whitelisted(r, wlkeys) {
				http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Whitelisted checks if the current request is from a whitelisted PK
// without blocking. Used for UI rendering (show/hide links).
func Whitelisted(r *http.Request, wlkeys []cipher.PubKey) bool {
	if len(wlkeys) == 0 {
		return true
	}
	remotePK := extractPK(r)
	if remotePK.Null() {
		return false
	}
	return slices.Contains(wlkeys, remotePK)
}

// RemotePK returns the dmsg-authenticated PK from RemoteAddr, or null. Handlers use it to
// attribute requests, so a visor can only write its own survey.
func RemotePK(r *http.Request) cipher.PubKey {
	return extractPK(r)
}

func extractPK(r *http.Request) cipher.PubKey {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	var pk cipher.PubKey
	if err := pk.Set(host); err != nil {
		return cipher.PubKey{}
	}
	return pk
}
