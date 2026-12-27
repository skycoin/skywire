// Package commands cmd/apps/skychat/commands/profile.go c4-app-chat
//
// HTTP access to skychat profiles, our own and a peer's, over the visor RPC. Without
// --pair-enable the routes are absent and the UI reads 404 as no profiles.
package commands

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/address"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// registerProfileHTTPHandlers wires /profile/peer and /profile, both exact patterns.
func registerProfileHTTPHandlers(mux *http.ServeMux) {
	if !pairEnable {
		return
	}
	mux.HandleFunc("/profile", requireAuthFunc(profileHandler()))
	mux.HandleFunc("/profile/peer", requireAuthFunc(waitsOnPeer(profilePeerHandler())))
}

// profileHandler serves GET and POST /profile, where {"clear":true} removes it. A GET with
// nothing set still returns the key and address.
func profileHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pairRPCAlive() {
			http.Error(w, "profile unavailable (visor RPC unavailable)", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			var p visorapi.Profile
			if err := pairRPCCall("ProfileGet", func(c visorapi.API) error {
				out, e := c.ProfileGet()
				p = out
				return e
			}); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, p)

		case http.MethodPost:
			var body visorapi.ProfileSetArgs
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
				return
			}
			var p visorapi.Profile
			if err := pairRPCCall("ProfileSet", func(c visorapi.API) error {
				out, e := c.ProfileSet(body)
				p = out
				return e
			}); err != nil {
				// A rejected avatar is bad user input, so answer 400 and the UI shows the reason.
				code := http.StatusInternalServerError
				if isProfileInputError(err) {
					code = http.StatusBadRequest
				}
				http.Error(w, err.Error(), code)
				return
			}
			writeJSON(w, p)

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// profilePeerHandler serves GET /profile/peer?pk=. An unreachable or silent peer is 404, which
// the UI treats as routine.
func profilePeerHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pairRPCAlive() {
			http.Error(w, "profile unavailable (visor RPC unavailable)", http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		raw := strings.TrimSpace(r.URL.Query().Get("pk"))
		if raw == "" {
			http.Error(w, "pk required", http.StatusBadRequest)
			return
		}
		// Accept a full skychat:// address as well as a bare key: the UI
		// hands over whatever the user pasted, same as /group/catalog.
		var pk cipher.PubKey
		if addr, err := address.Parse(raw); err == nil {
			pk = addr.PK
		} else if err := pk.Set(raw); err != nil {
			http.Error(w, "invalid pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		var p visorapi.Profile
		if err := pairRPCCall("ProfileFetch", func(c visorapi.API) error {
			out, e := c.ProfileFetch(pk)
			p = out
			return e
		}); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, p)
	}
}

// isProfileInputError reports a ProfileSet error caused by user input. It matches text because
// net/rpc flattens errors, so errors.Is cannot work.
func isProfileInputError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, s := range []string{"avatar too large", "avatar must be"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
