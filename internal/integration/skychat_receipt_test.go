//go:build !no_ci

package integration_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestEnv_SkychatSendReceipt checks that visor-b really receives a DM, using
// `skychat send --wait` and its "Acked by" print, not just the sender's HTTP 200.
func TestEnv_SkychatSendReceipt(t *testing.T) {
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB}).
		AddDefaultTransports(visorA, []string{visorB})

	env.VerifyAppRunning(t, visorA, "skychat")
	env.VerifyAppRunning(t, visorB, "skychat")

	pkB := env.visorPKs[visorB]
	require.NotEmpty(t, pkB, "visor-B PK not gathered")

	// Unique, space-free marker (env.Exec splits the command on spaces).
	marker := fmt.Sprintf("e2e-receipt-%d", time.Now().UnixNano())

	// The CLI targets visor-a's chat-app, which delivers to visor-b and relays the chat-ack
	// back.
	sendCmd := fmt.Sprintf(
		"/release/skywire cli skychat send --addr %s:8001 --to %s --net skynet -m %s --wait 10s",
		visorA, pkB, marker)

	var out string
	var err error
	acked := false
	for attempt := 1; attempt <= 4 && !acked; attempt++ {
		out, err = env.Exec(sendCmd)
		if err == nil && strings.Contains(out, "Acked by") {
			acked = true
			break
		}
		t.Logf("skychat send A->B attempt %d not acked: err=%v out=%.200q", attempt, err, out)
		time.Sleep(5 * time.Second)
	}
	require.Truef(t, acked, "A->B skychat DM never acked by visor-B: last err=%v out=%q", err, out)
	require.Containsf(t, out, pkB, "ack line should name the recipient PK: %q", out)
	t.Logf("A->B skychat DM acked by visor-B (%s) — receipt confirmed", pkB)
}
