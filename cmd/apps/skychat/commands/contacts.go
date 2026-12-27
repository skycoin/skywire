// Package commands cmd/apps/skychat/commands/contacts.go c4-app-chat
//
// HTTP surface of the nicknames (/contacts) and of the visor contact book (/contacts/book).
// Names are served from Go so notifications and native call screens can use them too.
package commands

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/contacts"
)

// contactStore is the open address book, or nil when it could not be opened. Every path then
// falls back to the shortened key so that chat still starts.
var contactStore *contacts.Store

// registerContactHandlers wires the address-book routes.
func registerContactHandlers(mux *http.ServeMux) {

	mux.HandleFunc("/contacts/import", requireAuthFunc(contactsImportHandler))
	mux.HandleFunc("/contacts/book/import", requireAuthFunc(contactsBookImportHandler))
	mux.HandleFunc("/contacts/book", requireAuthFunc(contactsBookHandler))
	mux.HandleFunc("/contacts", requireAuthFunc(contactsHandler))
}

// contactStorePath is where the book lives, in the app's work dir. It is named for the
// identity, so the visor's key is part of the name (see identity.go).
func contactStorePath() string {
	return identityStatePath(stateDir(), identityScope(), "skychat-contacts.json")
}

// openContactStore opens the address book at path, logging and continuing on
// failure. Called once at startup.
func openContactStore(path string) {
	store, err := contacts.OpenStore(path)
	if err != nil {
		appLog("Contacts: address book unavailable (%v) — names will show as keys", err)
		return
	}
	contactStore = store
}

func contactsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, shownNames())
	case http.MethodPost:
		var body struct {
			PK   string `json:"pk"`
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if contactStore == nil {
			http.Error(w, "address book unavailable", http.StatusServiceUnavailable)
			return
		}
		stored, err := contactStore.Set(body.PK, body.Name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"pk": body.PK, "name": stored})
	default:
		http.Error(w, "GET or POST only", http.StatusMethodNotAllowed)
	}
}

// contactsImportHandler takes a UI's own older store and fills what the book
// does not have yet. Never overwrites — see contacts.Store.Merge.
func contactsImportHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Names map[string]string `json:"names"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if contactStore == nil {
		http.Error(w, "address book unavailable", http.StatusServiceUnavailable)
		return
	}
	added, err := contactStore.Merge(body.Names)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if added > 0 {
		appLog("Contacts: imported %d name(s) from the UI's local store", added)
	}
	writeJSON(w, map[string]int{"added": added})
}

// contactNames is the whole book, never nil so the UI always gets an object.
func contactNames() map[string]string {
	if contactStore == nil {
		return map[string]string{}
	}
	return contactStore.All()
}

// displayName names a peer by skychat nickname, then visor contact book, then shortened key.
// It never fetches the peer's published name, because a notification path must not use it.
func displayName(pk string) string {
	if name := contactStore.Name(pk); name != "" {
		return name
	}
	if name := bookNames()[pk]; name != "" {
		return name
	}
	return shortHexPK(pk)
}

// visorBookAPI is the part of the app client that reaches the visor contact
// book.
type visorBookAPI interface {
	ContactNames() (map[string]string, error)
	ChatContactSave(pk cipher.PubKey, name string) (bool, error)
	ChatContactForget(pk cipher.PubKey) error
}

// visorBook is the visor contact book, or nil when skychat runs standalone.
// A variable so tests can stand in for the visor.
var visorBook = func() visorBookAPI {
	if appCl == nil {
		return nil
	}
	return appCl
}

// bookTTL bounds how stale the visor contact book can be here. It is read on
// every notification, so it is cached rather than fetched per message.
const bookTTL = 30 * time.Second

var book struct {
	mu      sync.Mutex
	names   map[string]string
	fetched time.Time
}

// bookNames is the visor contact book as key hex to name. Standalone, or when
// the visor cannot answer, it is the last copy fetched (empty at first).
func bookNames() map[string]string {
	vb := visorBook()
	book.mu.Lock()
	stale := vb != nil && time.Since(book.fetched) >= bookTTL
	if stale {
		book.fetched = time.Now()
	}
	names := book.names
	book.mu.Unlock()
	if !stale {
		return names
	}
	// Fetched outside the lock so a slow visor never stalls other callers.
	fresh, err := vb.ContactNames()
	if err != nil {
		return names
	}
	book.mu.Lock()
	book.names = fresh
	book.mu.Unlock()
	return fresh
}

// bookRefresh fetches the visor contact book now, for a page that has just
// opened or changed it. ok is false when there is no visor book to read.
func bookRefresh() (names map[string]string, ok bool) {
	vb := visorBook()
	if vb == nil {
		return nil, false
	}
	fresh, err := vb.ContactNames()
	if err != nil {
		return nil, false
	}
	book.mu.Lock()
	book.names, book.fetched = fresh, time.Now()
	book.mu.Unlock()
	return fresh, true
}

// bookContactName is the given name, else the nickname, else the shortened key, because a
// visor contact needs a name.
func bookContactName(pk cipher.PubKey, given string) string {
	if name := strings.TrimSpace(given); name != "" {
		return name
	}
	if name := contactStore.Name(pk.Hex()); name != "" {
		return name
	}
	return shortHexPK(pk.Hex())
}

func contactsBookHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		names, ok := bookRefresh()
		if names == nil {
			names = map[string]string{}
		}
		writeJSON(w, map[string]any{"available": ok, "contacts": names})
		return
	}
	vb := visorBook()
	if vb == nil {
		http.Error(w, "no visor contact book (skychat runs standalone)", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodPost:
		var body struct {
			PK   string `json:"pk"`
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		var pk cipher.PubKey
		if err := pk.Set(strings.TrimSpace(body.PK)); err != nil {
			http.Error(w, "invalid pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		added, err := vb.ChatContactSave(pk, bookContactName(pk, body.Name))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		bookRefresh()
		writeJSON(w, map[string]any{"pk": pk.Hex(), "added": added})
	case http.MethodDelete:
		var pk cipher.PubKey
		if err := pk.Set(strings.TrimSpace(r.URL.Query().Get("pk"))); err != nil {
			http.Error(w, "invalid pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := vb.ChatContactForget(pk); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		bookRefresh()
		writeJSON(w, map[string]string{"pk": pk.Hex()})
	default:
		http.Error(w, "GET, POST or DELETE only", http.StatusMethodNotAllowed)
	}
}

// contactsBookImportHandler moves the page's old localStorage contacts into the visor book.
// Keys the book holds are kept, and malformed keys are skipped without failing the batch.
func contactsBookImportHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	vb := visorBook()
	if vb == nil {
		http.Error(w, "no visor contact book (skychat runs standalone)", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		PKs []string `json:"pks"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.PKs) > contacts.MaxEntries {
		http.Error(w, "too many keys", http.StatusRequestEntityTooLarge)
		return
	}
	added := 0
	for _, s := range body.PKs {
		var pk cipher.PubKey
		if pk.Set(strings.TrimSpace(s)) != nil {
			continue
		}
		ok, err := vb.ChatContactSave(pk, bookContactName(pk, ""))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if ok {
			added++
		}
	}
	bookRefresh()
	if added > 0 {
		appLog("Contacts: moved %d saved contact(s) from the UI's local store to the visor contact book", added)
	}
	writeJSON(w, map[string]int{"added": added})
}

// shownNames is what the UI displays: the contact book, overlaid by skychat's
// own nicknames so a nickname still wins. The export keeps only nicknames.
func shownNames() map[string]string {
	out := make(map[string]string)
	maps.Copy(out, bookNames())
	maps.Copy(out, contactNames())
	return out
}
