package visor

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestHeartbeatURL checks the heartbeat target is TPD's clearnet address, else dmsg. A
// wrong source once silently stopped the heartbeat.
func TestHeartbeatURL(t *testing.T) {
	require.Equal(t, "http://tpd", heartbeatURL("http://tpd", "dmsg://tpd:80"))
	require.Equal(t, "dmsg://tpd:80", heartbeatURL("", "dmsg://tpd:80"))
	require.Equal(t, "", heartbeatURL("", ""))
}
