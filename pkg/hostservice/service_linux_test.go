//go:build linux && !android

// Package hostservice pkg/hostservice/service_linux_test.go c2-vis-service
package hostservice

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStatusParse(t *testing.T) {
	s, err := statusParse("LoadState=loaded\nActiveState=active\nUnitFileState=disabled")
	require.NoError(t, err)
	require.Equal(t, Status{Running: true, State: "active"}, s)
	s, err = statusParse("LoadState=loaded\nActiveState=inactive\nUnitFileState=enabled\n")
	require.NoError(t, err)
	require.Equal(t, Status{Boot: true, State: "inactive"}, s)
	_, err = statusParse("LoadState=not-found\nActiveState=inactive\nUnitFileState=")
	require.ErrorIs(t, err, ErrNotInstalled)
}
