// Package commands cmd/apps/skychat/commands/link.go c4-app-chat
//
// The peer link endpoint. The UI asks for a link before sending, since route setup is slow,
// and it is the same cached conn Send would make.
package commands

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
)

// linkDialTimeout bounds one attempt. It is generous because skynet route setup is slow and
// the UI shows what it is waiting for.
const linkDialTimeout = 45 * time.Second

// linkState is one peer's link as the UI sees it. Err is the last failure and is cleared when
// a new attempt starts.
type linkState struct {
	Ready      bool   `json:"ready"`
	Connecting bool   `json:"connecting"`
	Err        string `json:"error,omitempty"`
	// Network the dial went out over, for the UI's own reporting.
	Network string `json:"network,omitempty"`
}

// linkStore tracks in-flight dials so a chat that is polling — or a user
// tapping Retry — cannot stack attempts on the same peer.
type linkStore struct {
	mu   sync.Mutex
	dial map[cipher.PubKey]bool
	err  map[cipher.PubKey]string
}

var links = &linkStore{
	dial: make(map[cipher.PubKey]bool),
	err:  make(map[cipher.PubKey]string),
}

// state reports pk's link without touching the network.
func (s *linkStore) state(pk cipher.PubKey) linkState {
	ready := chatCtrl != nil && chatCtrl.Connected(pk)
	s.mu.Lock()
	defer s.mu.Unlock()
	st := linkState{Ready: ready, Connecting: s.dial[pk]}
	// A live link makes any earlier failure history, not news.
	if !ready {
		st.Err = s.err[pk]
	}
	return st
}

// ensure starts a dial to pk if nothing is cached or in flight and returns the current state.
// It never blocks on the network.
func (s *linkStore) ensure(pk cipher.PubKey, netType appnet.Type) linkState {
	if chatCtrl == nil {
		return linkState{Err: "chat transport unavailable"}
	}
	if chatCtrl.Connected(pk) {
		return linkState{Ready: true}
	}
	s.mu.Lock()
	if s.dial[pk] {
		s.mu.Unlock()
		return linkState{Connecting: true, Network: string(netType)}
	}
	s.dial[pk] = true
	delete(s.err, pk) // a new attempt is not the old attempt's failure
	s.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), linkDialTimeout)
		defer cancel()
		err := chatCtrl.Connect(ctx, pk, netType)
		s.mu.Lock()
		delete(s.dial, pk)
		if err != nil {
			s.err[pk] = err.Error()
		}
		s.mu.Unlock()
		if err != nil && chatLog != nil {
			chatLog.Warnf("skychat: link to %s over %s failed: %v", pk.Hex()[:8], netType, err)
		}
	}()
	return linkState{Connecting: true, Network: string(netType)}
}

// linkNetwork resolves the UI's network choice. "auto" is dmsg first as in the send path, so a
// send reuses the link.
func linkNetwork(name string) (appnet.Type, bool) {
	switch name {
	case "", "auto":
		if chatCtrlHasNetwork(appnet.TypeDmsg) {
			return appnet.TypeDmsg, true
		}
		return appnet.TypeSkynet, true
	case "dmsg":
		return appnet.TypeDmsg, true
	case "skynet":
		return appnet.TypeSkynet, true
	default:
		return "", false
	}
}

// chatCtrlHasNetwork reports whether net is enabled, using the same two flags the controller
// was built from.
func chatCtrlHasNetwork(net appnet.Type) bool {
	switch net {
	case appnet.TypeDmsg:
		return useDmsg
	case appnet.TypeSkynet:
		return useSkynet
	default:
		return false
	}
}

// linkHandler serves GET /link?pk= (state only) and POST /link {pk, network}, which starts a
// dial and answers at once because a route can take a minute.
func linkHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var (
			pkHex   string
			network string
		)
		switch r.Method {
		case http.MethodGet:
			pkHex = r.URL.Query().Get("pk")
			network = r.URL.Query().Get("network")
		case http.MethodPost:
			var body struct {
				PK      string `json:"pk"`
				Network string `json:"network"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
				return
			}
			pkHex, network = body.PK, body.Network
		default:
			http.Error(w, "GET or POST only", http.StatusMethodNotAllowed)
			return
		}

		// An empty string parses into the null key without error, so it must not become a dial.
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(pkHex)); err != nil {
			http.Error(w, "bad pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		if pk.Null() {
			http.Error(w, "bad pk: empty", http.StatusBadRequest)
			return
		}

		if r.Method == http.MethodGet {
			writeJSON(w, links.state(pk))
			return
		}

		netType, ok := linkNetwork(network)
		if !ok {
			http.Error(w, "invalid network type: use 'auto', 'skynet' or 'dmsg'", http.StatusBadRequest)
			return
		}
		writeJSON(w, links.ensure(pk, netType))
	}
}
