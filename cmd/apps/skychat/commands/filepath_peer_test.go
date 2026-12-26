// Package commands cmd/apps/skychat/commands/filepath_peer_test.go c4-app-chat
package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/skycoin/skywire/pkg/skychat/xfer"
)

// TestPeerIDsStayInDownloads checks every path built from an id a peer chose.
func TestPeerIDsStayInDownloads(t *testing.T) {
	dir, err := downloadsDir()
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(dir), "outside.json")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) }) //nolint:errcheck

	for _, id := range []string{"../outside", "/../../outside", `..\outside`, "..", "a/../../outside"} {
		for _, name := range []string{"", "x.json", "outside.json", "../outside.json", "..", `..\outside.json`} {
			if p, ok := findFileSent(id, name); ok {
				t.Errorf("findFileSent(%q, %q) = %s", id, name, p)
			}
			if p, ok := findFileByID(id, name); ok {
				t.Errorf("findFileByID(%q, %q) = %s", id, name, p)
			}
			for _, base := range []string{safeFileName(name, id), sentCopyName(xfer.Offer{ID: id, Name: name})} {
				if strings.ContainsAny(base, `/\`) || filepath.Dir(filepath.Join(dir, base)) != dir {
					t.Errorf("id %q, name %q: %q leaves the downloads directory", id, name, base)
				}
			}
		}
	}
}

// TestPeerCannotFetchByName: a file from somebody else is held under its name,
// and a third peer must not get it by asking for that name.
func TestPeerCannotFetchByName(t *testing.T) {
	dir, err := downloadsDir()
	if err != nil {
		t.Fatal(err)
	}
	received := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(received, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(received) }) //nolint:errcheck

	for _, id := range []string{"report", "0123456789abcdef", "x"} {
		if p, ok := findFileSent(id, "report.pdf"); ok {
			t.Errorf("findFileSent(%q) = %s", id, p)
		}
	}
}
