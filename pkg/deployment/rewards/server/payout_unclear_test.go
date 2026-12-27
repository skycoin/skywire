// Package rewardsserver pkg/deployment/rewards/server/payout_unclear_test.go c3-app-rewards
package rewardsserver

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/deployment/rewards"
)

func payoutTxnKnownSet(t *testing.T, known bool) {
	t.Helper()
	old := payoutTxnKnown
	t.Cleanup(func() { payoutTxnKnown = old })
	payoutTxnKnown = func(string) (bool, error) { return known, nil }
}

// A send that timed out keeps the day reserved, so that nobody pays it twice, and the
// day is paid as soon as the node has the transaction.
func TestUnclearSendKeepsTheDay(t *testing.T) {
	dir := raceHist(t, "1.000000", "2.000000")
	raw, hash := raceTxn(t, dir), raceHash(t, dir)
	id, err := rewards.TransactionID(raw)
	require.NoError(t, err)

	payoutTxnKnownSet(t, false)
	_, _, err = sendPayout(dir, raw, hash, func() (string, error) { return "", errors.New("signal: killed") })
	require.ErrorIs(t, err, errBroadcastUnclear)
	require.Contains(t, err.Error(), id)
	_, _, err = nextPayout(dir)
	require.ErrorIs(t, err, errPayoutPending)

	payoutTxnKnownSet(t, true)
	_, _, err = nextPayout(dir)
	require.ErrorIs(t, err, errNoPayout)
	got, err := os.ReadFile(filepath.Join(dir, raceDay+".txt")) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, id, strings.TrimSpace(string(got)))
}

// The node has the transaction although the command failed, so the day is paid.
func TestFailedCommandOfASentTransaction(t *testing.T) {
	dir := raceHist(t, "1.000000", "2.000000")
	payoutTxnKnownSet(t, true)
	_, txid, err := sendPayout(dir, raceTxn(t, dir), raceHash(t, dir), func() (string, error) { return "", errors.New("exit status 1") })
	require.NoError(t, err)
	require.Len(t, txid, 65, "an id and a line end")
	require.False(t, undistributed(dir, raceDay))
}

func TestRefusedSendFreesTheDay(t *testing.T) {
	payoutTxnKnownSet(t, false)
	for _, out := range []string{"400 Bad Request - no", "503 Service Unavailable - no peers", "dial tcp 127.0.0.1:6420: connect: connection refused"} {
		dir := raceHist(t, "1.000000", "2.000000")
		_, _, err := sendPayout(dir, raceTxn(t, dir), raceHash(t, dir), func() (string, error) { return out, errors.New("exit status 1") })
		require.Equal(t, http.StatusInternalServerError, payoutCode(err))
		require.True(t, undistributed(dir, raceDay), out)
	}
}

func TestPayoutWaitsForTheDayToClose(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	require.False(t, payoutClosed("2026-12-01", day.Add(24*time.Hour+10*time.Minute)))
	require.True(t, payoutClosed("2026-12-01", day.Add(24*time.Hour+17*time.Minute)))
}

func TestIneligibleReasonIsText(t *testing.T) {
	require.NotContains(t, ineligibleReasonLink("<script>x</script>"), "<script")
	require.Equal(t, "No UUID", ineligibleReasonPublic("192.0.2.7"))
	require.Contains(t, ineligibleReasonLink("No transports"), `href="/#transports"`)
}
