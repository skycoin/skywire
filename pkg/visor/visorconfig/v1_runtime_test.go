//go:build !js

package visorconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestUpdateBoolArg checks that true gives a bare "--flag", false removes it, and old
// malformed forms are cleaned up.
func TestUpdateBoolArg(t *testing.T) {
	mk := func(args ...string) *Launcher {
		return &Launcher{Apps: appsList{{Name: "skysocks-client", Args: args}}}
	}
	got := func(l *Launcher) []string { return l.Apps[0].Args }

	t.Run("true adds a bare --flag", func(t *testing.T) {
		l := mk("--srv", "PK")
		updateBoolArg(l, "skysocks-client", "--reconnect", true)
		assert.Equal(t, []string{"--srv", "PK", "--reconnect"}, got(l))
	})

	t.Run("true is idempotent", func(t *testing.T) {
		l := mk("--srv", "PK", "--reconnect")
		updateBoolArg(l, "skysocks-client", "--reconnect", true)
		assert.Equal(t, []string{"--srv", "PK", "--reconnect"}, got(l))
	})

	t.Run("false removes the flag", func(t *testing.T) {
		l := mk("--srv", "PK", "--reconnect")
		updateBoolArg(l, "skysocks-client", "--reconnect", false)
		assert.Equal(t, []string{"--srv", "PK"}, got(l))
	})

	t.Run("cleans up the old single-dash -flag=value form", func(t *testing.T) {
		l := mk("--srv", "PK", "-reconnect=true")
		updateBoolArg(l, "skysocks-client", "--reconnect", true)
		assert.Equal(t, []string{"--srv", "PK", "--reconnect"}, got(l))
	})

	t.Run("cleans up a stray <flag> true pair", func(t *testing.T) {
		l := mk("--srv", "PK", "--reconnect", "true")
		updateBoolArg(l, "skysocks-client", "--reconnect", false)
		assert.Equal(t, []string{"--srv", "PK"}, got(l))
	})
}
