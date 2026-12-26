package router

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// TestNewRouteMuxDefaultsToECF checks every mux defaults to ECF, which spills to a slow leg
// only once the fast one is saturated.
func TestNewRouteMuxDefaultsToECF(t *testing.T) {
	m := newRouteMux(logging.NewMasterLogger().PackageLogger("mux"), true)
	require.Equal(t, WeightModeECF, m.tpSelector.Mode())
	// Cold ECF state (no SetECFState yet) must not panic and must fall back to
	// the schedule (leg 0) rather than erroring.
	require.Equal(t, 0, m.tpSelector.SelectECF(1200))
}
