// Package commands cmd/skywire/commands/autoconfig_flags_test.go c4-vis-cli
package commands

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
)

// Every flag whose help names a skywire.conf variable has to write it.
func TestEveryAutoconfigFlagGivesAnEdit(t *testing.T) {
	restore := autoconfigVals
	t.Cleanup(func() { autoconfigVals = restore })
	for _, flag := range autoconfigcmd.Describe() {
		if flag.EnvKey == "" {
			continue
		}
		autoconfigVals = autoconfigcmd.Values{}
		cmd := autoconfigcmd.New(&autoconfigVals)
		value := map[string]string{"bool": "true", "int": "7"}[flag.Type]
		if value == "" {
			value = "x"
		}
		if err := cmd.ParseFlags([]string{"--" + flag.Name + "=" + value}); err != nil {
			t.Fatalf("--%s: %v", flag.Name, err)
		}
		written := false
		for _, e := range collectSkyenvEdits(cmd) {
			written = written || e.Key == flag.EnvKey
		}
		if !written {
			t.Errorf("--%s does not write %s", flag.Name, flag.EnvKey)
		}
	}
}

func TestSkyenvMistyped(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "skywire-config.json")
	r := resolvedConfig{skyenvPath: filepath.Join(dir, "skywrie.conf"), skyenvMissing: true, configPath: config}
	if skyenvMistyped(r) {
		t.Error("a first run has nothing to lose")
	}
	if err := os.WriteFile(config, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !skyenvMistyped(r) {
		t.Error("an existing config must not be replaced by defaults")
	}
	r.skyenvMissing = false
	if skyenvMistyped(r) {
		t.Error("the file is there")
	}
}
