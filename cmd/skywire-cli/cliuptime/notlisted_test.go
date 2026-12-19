// Package cliuptime cmd/skywire-cli/cliuptime/notlisted_test.go c4-vis-cli
package cliuptime

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/uptimestats"
)

func TestNotListedNote(t *testing.T) {
	listed, _ := cipher.GenerateKeyPair()
	missing, _ := cipher.GenerateKeyPair()
	entries := []uptimestats.VisorSummary{{PK: listed}}

	run := func(key string, visors []string) string {
		var errBuf bytes.Buffer
		c := &cobra.Command{}
		c.SetErr(&errBuf)
		notListedNote(c, key, visors, entries)
		return errBuf.String()
	}

	if got := run(listed.Hex(), nil); got != "" {
		t.Fatalf("listed key printed %q", got)
	}
	if got := run(missing.Hex(), nil); !strings.Contains(got, "not in the uptime tracker's current list") {
		t.Fatalf("missing key printed %q", got)
	}
	if got := run("", []string{missing.Hex()}); !strings.Contains(got, missing.Hex()) {
		t.Fatalf("missing visors key printed %q", got)
	}
}
