package clisshd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestResolveServerSKPrefersVisorFlag(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, sk cipher.SecKey) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(`{"sk":"`+sk.Hex()+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	_, ptySK := cipher.GenerateKeyPair()
	_, visorSK := cipher.GenerateKeyPair()
	ptyConf, visorConf := write("pty.json", ptySK), write("visor.json", visorSK)
	for _, tc := range []struct {
		name, visor string
		want        cipher.SecKey
	}{{"both", visorConf, visorSK}, {"conf only", "", ptySK}} {
		got, err := resolveServerSK(ptyConf, tc.visor)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: wrong key", tc.name)
		}
	}
}

func TestBadLogLevelIsRefused(t *testing.T) {
	old := sshdLog
	defer func() { sshdLog = old }()
	sshdLog = "loud"
	if err := RootCmd.RunE(RootCmd, nil); err == nil {
		t.Fatal("no error")
	}
}
