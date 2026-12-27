// Package pv cmd/skywire-cli/commands/pv/versions_test.go c4-vis-cli
package pv

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVersionsByPK(t *testing.T) {
	got, err := versionsByPK(`[{"pk":"a","version":"v1.3.34 dirty"},{"pk":"b"}]`)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"a": "v1.3.34"}, got)
	_, err = versionsByPK("")
	require.Error(t, err)
}
