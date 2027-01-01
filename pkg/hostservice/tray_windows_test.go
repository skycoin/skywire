//go:build windows && !tinygo

// Package hostservice pkg/hostservice/tray_windows_test.go c2-vis-service
package hostservice

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTraySessionsTake(t *testing.T) {
	if err := traySessionsSave([]string{"2", "3"}); err != nil {
		t.Skip("needs administrator rights:", err)
	}
	sessions, err := traySessionsTake()
	require.NoError(t, err)
	require.Equal(t, []string{"2", "3"}, sessions)
	sessions, err = traySessionsTake()
	require.NoError(t, err)
	require.Empty(t, sessions, "a second start opens no icons")

	require.NoError(t, traySessionsSave(nil))
	sessions, err = traySessionsTake()
	require.NoError(t, err)
	require.Empty(t, sessions)
}
