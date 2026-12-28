// Tests that no call of the Empty Metrics panics.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/require"
)

var _ Metrics = Empty{}

// exercise calls every Metrics method, including an out-of-range delta, so a panic fails
// the test.
func exercise(m Metrics) {
	m.SetClientsCount(7)
	m.SetPacketsPerSecond(100)
	m.SetPacketsPerMinute(6000)
	for _, d := range []DeltaType{DeltaConnect, DeltaDisconnect, DeltaFailed, DeltaType(42)} {
		m.RecordSession(d)
		m.RecordStream(d)
	}
}

func TestEmpty(t *testing.T) {
	m := NewEmpty()
	require.NotPanics(t, func() { exercise(m) })
}
