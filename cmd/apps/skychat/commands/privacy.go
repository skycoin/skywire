// Package commands cmd/apps/skychat/commands/privacy.go c4-app-chat
package commands

import (
	"encoding/json"
	"net/http"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/privacy"
)

var privacyStore *privacy.Store

func registerPrivacyHandlers(mux *http.ServeMux) {
	mux.HandleFunc("/privacy", requireAuthFunc(privacyHandler))
	mux.HandleFunc("/privacy/block", requireAuthFunc(privacyBlockHandler))
	mux.HandleFunc("/privacy/accept", requireAuthFunc(privacyAcceptHandler))
	mux.HandleFunc("/privacy/caller", requireAuthFunc(privacyCallerHandler))
}

// callerHeld reports whether a call from pk waits for approval as a message would:
// approval is on and pk is not accepted, named or written to.
func callerHeld(pk string) bool {
	if inboundVerdict(pk) != privacy.Request {
		return false
	}
	var key cipher.PubKey
	if key.Set(pk) != nil {
		return true
	}
	return !haveWrittenTo(key)
}

// privacyCallerHandler serves GET /privacy/caller?pk=, so a UI can keep a held
// call off its ringing screen: {"held": true}.
func privacyCallerHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]bool{"held": callerHeld(r.URL.Query().Get("pk"))})
}

func privacyStorePath() string {
	return identityStatePath(stateDir(), identityScope(), "skychat-privacy.json")
}

func openPrivacyStore(path string) {
	store, err := privacy.OpenStore(path)
	if err != nil {
		appLog("Privacy: block list unavailable (%v), every peer can message", err)
		return
	}
	privacyStore = store
}

// inboundVerdict decides a direct message, a file or a pair invite from pk. A
// named contact needs no acceptance: naming someone says you know them.
func inboundVerdict(pk string) privacy.Verdict {
	return privacyStore.Verdict(pk, contactStore != nil && contactStore.Name(pk) != "")
}

// pendingRequests lists the peers in the history whose messages wait for the
// user to accept or block them.
func pendingRequests() []string {
	out := []string{}
	if !privacyStore.Approval() || historyStore == nil {
		return out
	}
	peers, err := historyStore.Peers()
	if err != nil {
		return out
	}
	for _, pk := range peers {
		if inboundVerdict(pk) == privacy.Request {
			out = append(out, pk)
		}
	}
	return out
}

type privacyState struct {
	Approval bool     `json:"approval"`
	Blocked  []string `json:"blocked"`
	Requests []string `json:"requests"`
}

func currentPrivacy() privacyState {
	return privacyState{
		Approval: privacyStore.Approval(),
		Blocked:  privacyStore.BlockedList(),
		Requests: pendingRequests(),
	}
}

// privacyHandler: GET the state, POST {"approval": bool} to turn approval on
// or off. Turning it on lets in everyone already in the history.
func privacyHandler(w http.ResponseWriter, r *http.Request) {
	if privacyStore == nil {
		http.Error(w, "privacy settings unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, currentPrivacy())
	case http.MethodPost:
		var body struct {
			Approval bool `json:"approval"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		var existing []string
		if historyStore != nil {
			existing, _ = historyStore.Peers() //nolint:errcheck // none is a fine seed
		}
		if err := privacyStore.SetApproval(body.Approval, existing); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, currentPrivacy())
	default:
		http.Error(w, "GET or POST only", http.StatusMethodNotAllowed)
	}
}

// privacyBlockHandler: POST {"pk": "...", "blocked": bool}.
func privacyBlockHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PK      string `json:"pk"`
		Blocked bool   `json:"blocked"`
	}
	if !decodePrivacyPost(w, r, &body) {
		return
	}
	if err := privacyStore.SetBlocked(body.PK, body.Blocked); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, currentPrivacy())
}

// privacyAcceptHandler: POST {"pk": "..."} lets a requesting peer in, and
// {"pk": "...", "accepted": false} ends that consent when the chat or contact goes.
func privacyAcceptHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PK       string `json:"pk"`
		Accepted *bool  `json:"accepted"`
	}
	if !decodePrivacyPost(w, r, &body) {
		return
	}
	set := privacyStore.Accept
	if body.Accepted != nil && !*body.Accepted {
		set = privacyStore.Unaccept
	}
	if err := set(body.PK); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, currentPrivacy())
}

func decodePrivacyPost(w http.ResponseWriter, r *http.Request, body any) bool {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return false
	}
	if privacyStore == nil {
		http.Error(w, "privacy settings unavailable", http.StatusServiceUnavailable)
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(body); err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}
