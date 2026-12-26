// Package cliconfig cmd/skywire-cli/commands/config/gen_regen_declared_test.go c4-vis-cli
package cliconfig

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// A value written in skywire.conf wins over the old config, also when it is the
// default. Without the variable the old value stays, except a 0.
func TestRegenHonorsDeclaredRouting(t *testing.T) {
	oldRegen, oldCache, oldConf, oldFile := regenerate, oldConfCache, conf, skyenvfile
	oldHops, oldCascade := genMinHops, cascadeRouteSetup
	t.Cleanup(func() {
		regenerate, oldConfCache, conf, skyenvfile = oldRegen, oldCache, oldConf, oldFile
		genMinHops, cascadeRouteSetup = oldHops, oldCascade
	})
	regenerate, cascadeRouteSetup = true, false
	skyenvfile = filepath.Join(t.TempDir(), "skywire.conf")

	for _, c := range []struct {
		file        string
		flag        int
		old, want   uint16
		wantCascade bool
	}{
		{"MINHOPS=1\nCASCADE=false\n", 1, 2, 1, false},
		{"MINHOPS=0\n", 0, 2, 0, true},
		{"MINHOPS=3\n", 3, 0, 3, true},
		{"", 1, 2, 2, true},
		{"", 1, 0, 1, true},
	} {
		require.NoError(t, os.WriteFile(skyenvfile, []byte(c.file), 0600))
		genMinHops = c.flag
		oldConfCache = &visorconfig.V1{Routing: &visorconfig.Routing{MinHops: c.old, EnableCascadeRouteSetup: true}}
		conf = new(visorconfig.V1)
		configureRouting()
		require.Equal(t, c.want, conf.Routing.MinHops, "%q with an old value of %d", c.file, c.old)
		require.Equal(t, c.wantCascade, conf.Routing.EnableCascadeRouteSetup, c.file)
	}
}
