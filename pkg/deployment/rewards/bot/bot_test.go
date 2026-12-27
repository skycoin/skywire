// Package rewardsbot pkg/deployment/rewards/bot/bot_test.go c3-app-rewards
package rewardsbot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// Each payout is announced once and in order, also two at a time and after an error.
func TestWatchAnnouncesEachPayout(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "hist"), 0o750))
	txFile := filepath.Join(dir, "transactions0.txt")
	write("transactions0.txt", "old\n")
	for day, txid := range map[string]string{"2026-12-20": "aaa", "2026-12-21": "bbb"} {
		write("hist/"+day+".txt", txid+"\n")
		write("hist/"+day+"_stats.txt", "date: "+day+"\n"+strings.Repeat("ü", 5000))
	}
	var got []string
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fails := 1
	time.AfterFunc(20*time.Millisecond, func() { write("transactions0.txt", "old\n\naaa\nbbb\n") })
	require.NoError(t, watch(ctx, txFile, 5*time.Millisecond, func(msg string) error {
		if fails > 0 {
			fails--
			return errors.New("not now")
		}
		if got = append(got, msg); len(got) == 2 {
			cancel()
		}
		return nil
	}))
	require.Len(t, got, 2)
	require.Contains(t, got[0], "transaction/aaa\n")
	require.Contains(t, got[1], "transaction/bbb\n")
	require.True(t, strings.HasSuffix(got[1], "hist/2026-12-21"))
	require.LessOrEqual(t, utf8.RuneCountInString(got[1]), maxMessageRunes)
}
