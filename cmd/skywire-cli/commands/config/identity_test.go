package cliconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// homeSet points os.UserHomeDir at dir: it reads USERPROFILE on Windows
// and HOME elsewhere.
func homeSet(t *testing.T, dir string) {
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// TestIdentityImportHomeConfig covers a visor with no /opt/skywire, as in
// the Android app: with no -i, import must edit the user's home config.
func TestIdentityImportHomeConfig(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root uses the package config")
	}
	home := t.TempDir()
	homeSet(t, home)
	conf := filepath.Join(home, skyenv.ConfigName)
	if err := os.WriteFile(conf, []byte(`{"version":"v1.3.117","pk":"","sk":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pk, sk := cipher.GenerateKeyPair()
	identityPath, identitySK = "", sk.Hex()
	t.Cleanup(func() { identitySK = "" })

	identityImportCmd.Run(identityImportCmd, nil)

	raw, err := os.ReadFile(conf) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	var got Identity
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.PK != pk || got.SK != sk {
		t.Fatalf("home config holds pk %s, want %s", got.PK.Hex(), pk.Hex())
	}
}

func TestIdentityFilePackageConfigWithoutHomeConfig(t *testing.T) {
	homeSet(t, t.TempDir())
	identityPath = ""
	if got := identityFile(); got != visorconfig.SkywireConfig() {
		t.Fatalf("identityFile() = %q, want %q", got, visorconfig.SkywireConfig())
	}
}
