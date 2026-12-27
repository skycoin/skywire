// Package commands cmd/apps/skychat/commands/transfer.go c4-app-chat
//
// Manual export and import of history and address book, as skychat does not sync. Identities
// and keys never travel, so importing a group's messages does not make you a member.
package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/skychat/history"
)

// archiveFormat and archiveVersion tag the file, so an import can refuse an unrelated JSON
// document instead of reading zero messages from it.
const (
	archiveFormat  = "skychat-archive"
	archiveVersion = 1

	// importMaxBytes bounds a POSTed archive, well past a real history and short of exhausting
	// memory.
	importMaxBytes = 64 << 20
)

// archive is the on-disk export. Every section is optional.
type archive struct {
	Format     string    `json:"format"`
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exported_at"`
	// Visor is the source visor's public key, for information only.
	Visor string `json:"visor,omitempty"`

	Contacts      map[string]string      `json:"contacts,omitempty"`
	Messages      []history.Message      `json:"messages,omitempty"`
	GroupMessages []history.GroupMessage `json:"group_messages,omitempty"`
}

// importReport is what /import answers with: every number the operator needs
// to decide whether the old device can be wiped.
type importReport struct {
	Contacts int `json:"contacts"`
	history.ImportResult
	// Persistence is false when this visor keeps no history, which explains zero message counts.
	Persistence bool `json:"persistence"`
}

func registerTransferHandlers(mux *http.ServeMux) {
	// "/export/" ignores its suffix, which only names the file. Android's WebView names it from
	// the URL and the import picker rejects "export.bin".
	mux.HandleFunc("/export/", requireAuthFunc(exportHandler))
	mux.HandleFunc("/export", requireAuthFunc(exportHandler))
	mux.HandleFunc("/import", requireAuthFunc(importHandler))
}

// exportArchiveName is the filename an export is offered under, and the one
// the UI puts in the URL.
func exportArchiveName(now time.Time) string {
	return "skychat-" + now.UTC().Format("2006-01-02") + ".json"
}

func exportHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}

	now := time.Now().UTC()
	out := archive{
		Format:     archiveFormat,
		Version:    archiveVersion,
		ExportedAt: now,
		Contacts:   contactNames(),
	}
	if appCl != nil {
		out.Visor = appCl.Config().VisorPK.Hex()
	}

	if historyStore != nil {
		msgs, groups, err := collectHistory()
		if err != nil {
			http.Error(w, "reading history: "+err.Error(), http.StatusInternalServerError)
			return
		}
		out.Messages = msgs
		out.GroupMessages = groups
	}

	name := exportArchiveName(now)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	// The archive is a snapshot of a live store; a cached copy served to a
	// later export would be worse than useless.
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		// The response is already streaming, so this can only be logged.
		appLog("Export: writing archive failed: %v", err)
		return
	}
	appLog("Export: %d message(s), %d group message(s), %d contact(s)",
		len(out.Messages), len(out.GroupMessages), len(out.Contacts))
}

// collectHistory reads every peer and group with no limit. The store's caps bound the size.
func collectHistory() ([]history.Message, []history.GroupMessage, error) {
	peers, err := historyStore.Peers()
	if err != nil {
		return nil, nil, fmt.Errorf("peers: %w", err)
	}
	var msgs []history.Message
	for _, peer := range peers {
		batch, err := historyStore.ListByPeer(peer, 0)
		if err != nil {
			return nil, nil, fmt.Errorf("peer %s: %w", shortHexPK(peer), err)
		}
		msgs = append(msgs, batch...)
	}

	groups, err := historyStore.Groups()
	if err != nil {
		return nil, nil, fmt.Errorf("groups: %w", err)
	}
	var groupMsgs []history.GroupMessage
	for _, id := range groups {
		batch, err := historyStore.ListByGroup(id, 0)
		if err != nil {
			return nil, nil, fmt.Errorf("group %s: %w", id, err)
		}
		groupMsgs = append(groupMsgs, batch...)
	}

	return msgs, groupMsgs, nil
}

func importHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, importMaxBytes)
	var in archive
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "not a readable archive: "+err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(in.Format) != archiveFormat {
		http.Error(w, "not a SkyChat archive", http.StatusBadRequest)
		return
	}
	if in.Version > archiveVersion {
		http.Error(w, fmt.Sprintf(
			"archive is version %d; this SkyChat reads up to %d — update it first",
			in.Version, archiveVersion), http.StatusBadRequest)
		return
	}

	report := importReport{Persistence: historyStore != nil}

	// The address book goes first, as it works without persistence. Merge only fills gaps.
	if len(in.Contacts) > 0 && contactStore != nil {
		added, err := contactStore.Merge(in.Contacts)
		if err != nil {
			http.Error(w, "importing contacts: "+err.Error(), http.StatusInternalServerError)
			return
		}
		report.Contacts = added
	}

	if historyStore != nil {
		res, err := historyStore.Import(in.Messages, in.GroupMessages)
		// A full store still reports what it managed — the counts are the
		// answer, and the error only names why the rest did not fit.
		report.ImportResult = res
		if err != nil {
			appLog("Import: %v (%d contact(s) still imported)", err, report.Contacts)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInsufficientStorage)
			_ = json.NewEncoder(w).Encode(struct { //nolint:errcheck
				importReport
				Error string `json:"error"`
			}{report, err.Error()})
			return
		}
	}

	appLog("Import: %d message(s), %d group message(s), %d contact(s), %d duplicate(s) skipped",
		report.Messages, report.GroupMessages, report.Contacts, report.Duplicates)
	writeJSON(w, report)
}
