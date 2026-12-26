package dmsg

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestQUICShortSessionsBackOffToTCP checks that two young QUIC deaths switch to TCP for
// quicBackoff, and a lived session clears the count.
func TestQUICShortSessionsBackOffToTCP(t *testing.T) {
	ce := &Client{}
	ce.log = logging.MustGetLogger("quic_backoff_test")
	pk, _ := cipher.GenerateKeyPair()

	require.False(t, ce.quicBackedOff(pk), "nothing recorded yet")
	ce.noteQUICShortSession(pk)
	require.False(t, ce.quicBackedOff(pk), "one young death is not a pattern")
	ce.noteQUICShortSession(pk)
	require.True(t, ce.quicBackedOff(pk), "two in a row: dial TCP for a while")

	other, _ := cipher.GenerateKeyPair()
	ce.noteQUICShortSession(other)
	ce.noteQUICSessionOK(other)
	ce.noteQUICShortSession(other)
	require.False(t, ce.quicBackedOff(other), "a session that lived clears the strikes")

	old := quicBackoff
	quicBackoff = -time.Second
	defer func() { quicBackoff = old }()
	third, _ := cipher.GenerateKeyPair()
	ce.noteQUICShortSession(third)
	ce.noteQUICShortSession(third)
	require.False(t, ce.quicBackedOff(third), "an expired backoff is over")
}

// TestCanDialTCPTreatsEmptyCarriersAsDefault checks that an empty list may fall back to
// TCP, an explicit one only if it names tcp.
func TestCanDialTCPTreatsEmptyCarriersAsDefault(t *testing.T) {
	ce := &Client{}
	ce.conf = &Config{}
	require.True(t, ce.canDialTCP(), "empty carriers = native default = TCP allowed")
	ce.conf.Carriers = []string{CarrierQUIC}
	require.False(t, ce.canDialTCP(), "an explicit list without tcp stays off TCP")
	ce.conf.Carriers = []string{CarrierQUIC, CarrierTCP}
	require.True(t, ce.canDialTCP())
}
