// Package commands cmd/apps/skychat/commands/pin.go c4-app-chat
//
// The chats pinned to the top of the list, kept on the visor so the
// hypervisor UI and the CLI show the same order.
package commands

import (
	"encoding/json"
	"net/http"

	"github.com/skycoin/skywire/pkg/skychat/pin"
)

var pinStore *pin.Store

func pinStorePath() string {
	return identityStatePath(stateDir(), identityScope(), "skychat-pins.json")
}

func openPinStore(path string) {
	store, err := pin.OpenStore(path)
	if err != nil {
		appLog("Pin: pinned chats unavailable (%v)", err)
		return
	}
	pinStore = store
}

type pinState struct {
	Pinned []string `json:"pinned"`
}

// pinsHandler: GET the pinned keys, top first; POST {"key": "<pk or group
// id>", "pinned": bool} pins or unpins one conversation.
func pinsHandler(w http.ResponseWriter, r *http.Request) {
	if pinStore == nil {
		http.Error(w, "pinned chats unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, pinState{Pinned: pinStore.List()})
	case http.MethodPost:
		var body struct {
			Key    string `json:"key"`
			Pinned bool   `json:"pinned"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := pinStore.SetPinned(body.Key, body.Pinned); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, pinState{Pinned: pinStore.List()})
	default:
		http.Error(w, "GET or POST only", http.StatusMethodNotAllowed)
	}
}
