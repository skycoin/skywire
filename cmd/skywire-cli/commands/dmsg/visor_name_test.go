// Package clidmsg cmd/skywire-cli/commands/dmsg/visor_name_test.go c4-vis-cli
package clidmsg

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestScpArgsKeyed(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("notes:today", nil, 0600))
	pk, _ := cipher.GenerateKeyPair()
	hex := pk.Hex()
	lookup := func(name string) (cipher.PubKey, error) {
		if name != "prod02" && name != "My Server" {
			return cipher.PubKey{}, errors.New("no visor " + name)
		}
		return pk, nil
	}
	for _, c := range []struct{ src, dst, wantSrc, wantDst string }{
		{"./f", "prod02:f", "./f", hex + ":f"},
		{"My Server:a:b", "f", hex + ":a:b", "f"},
		{"skynet://prod02:f", "f", "skynet://" + hex + ":f", "f"},
		{"notes:today", "prod02:", "notes:today", hex + ":"},
		{`C:\f`, "prod02:f", `C:\f`, hex + ":f"},
		{"./a:b", "prod02:f", "./a:b", hex + ":f"},
		{hex + ":f", "other:f", hex + ":f", "other:f"},
		{"f", "g", "f", "g"},
	} {
		src, dst, err := scpArgsKeyed([]string{c.src}, c.dst, lookup)
		require.NoError(t, err, c)
		require.Equal(t, []string{c.wantSrc, c.wantDst}, []string{src[0], dst})
	}
	for _, args := range [][2]string{{"prod02:f", "My Server:f"}, {"nobody:f", "f"}} {
		_, _, err := scpArgsKeyed(args[:1], args[1], lookup)
		require.Error(t, err, args)
	}
}

func TestCatTargetKeyed(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	lookup := func(string) (cipher.PubKey, error) { return pk, nil }
	got, err := catTargetKeyed("prod02:80", lookup)
	require.NoError(t, err)
	require.Equal(t, pk.Hex()+":80", got)
}
