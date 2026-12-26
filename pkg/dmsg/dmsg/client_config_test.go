package dmsg

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestConfigEnsureDefaultsUpdateIntervalForLiterals checks that a literal Config gets the
// client cadence, not the server's 1 minute fallback.
func TestConfigEnsureDefaultsUpdateIntervalForLiterals(t *testing.T) {
	conf := &Config{MinSessions: 1}
	conf.Ensure()
	require.Equal(t, DefaultUpdateInterval*5, conf.UpdateInterval,
		"a Config literal must default to the client cadence, not the 1-minute server one")
}

// An explicit interval is the caller's to choose and Ensure must not overwrite
// it — including a deliberately short one.
func TestConfigEnsureKeepsExplicitUpdateInterval(t *testing.T) {
	conf := &Config{MinSessions: 1, UpdateInterval: DefaultUpdateInterval}
	conf.Ensure()
	require.Equal(t, DefaultUpdateInterval, conf.UpdateInterval)
}

// DefaultConfig and an Ensure'd literal must not disagree about the cadence —
// the two paths drifting apart is what produced the bug above.
func TestConfigEnsureAgreesWithDefaultConfig(t *testing.T) {
	literal := &Config{}
	literal.Ensure()
	require.Equal(t, DefaultConfig().UpdateInterval, literal.UpdateInterval)
}
