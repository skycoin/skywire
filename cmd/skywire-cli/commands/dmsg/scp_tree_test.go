// Package clidmsg cmd/skywire-cli/commands/dmsg/scp_tree_test.go c4-vis-cli
package clidmsg

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgscp"
)

func TestSCPCopyParse(t *testing.T) {
	t.Chdir(t.TempDir())
	pk, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	lookup := func(name string) (cipher.PubKey, error) {
		switch name {
		case "pc":
			return pk, nil
		case "other":
			return other, nil
		}
		return cipher.PubKey{}, errors.New("no such visor")
	}
	parse := func(args ...string) (scpCopy, error) {
		sources, dst, err := scpArgsKeyed(args[:len(args)-1], args[len(args)-1], lookup)
		if err != nil {
			return scpCopy{}, err
		}
		return scpCopyParse(sources, dst)
	}

	c, err := parse("a", "b", "skynet://pc:to/")
	require.NoError(t, err)
	require.Equal(t, scpCopy{direction: scpDirUpload, peerPK: pk, scheme: "skynet", sources: []string{"a", "b"}, dst: "to/"}, c)
	c, err = parse("pc:a", pk.Hex()+":logs/*.log", ".")
	require.NoError(t, err)
	require.Equal(t, scpCopy{direction: scpDirDownload, peerPK: pk, sources: []string{"a", "logs/*.log"}, dst: "."}, c)

	for _, args := range [][]string{
		{"pc:a", "other:b", "."},
		{"pc:a", "b", "."},
		{"pc:a", "skynet://pc:b", "."},
		{"a", "pc:b", "pc:c"},
		{"a", "b", "c"},
		{"a", "nobody:b"},
	} {
		_, err := parse(args...)
		require.Error(t, err, args)
	}
}

func TestSCPCopyTreeNeeded(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("a[1]", nil, 0o600))
	for _, c := range []struct {
		direction scpDirection
		sources   []string
		recursive bool
		want      bool
	}{
		{scpDirUpload, []string{"a"}, false, false},
		{scpDirUpload, []string{"a"}, true, true},
		{scpDirUpload, []string{"a", "b"}, false, true},
		{scpDirUpload, []string{"a[1]"}, false, false},
		{scpDirUpload, []string{"*.txt"}, false, true},
		{scpDirDownload, []string{"a"}, false, false},
		{scpDirDownload, []string{"a[1]"}, false, true},
	} {
		require.Equal(t, c.want, scpCopy{direction: c.direction, sources: c.sources}.treeNeeded(c.recursive), c)
	}
}

func TestSCPPathAbs(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	dir, err := os.Getwd()
	require.NoError(t, err)
	sep := string(filepath.Separator)
	for in, want := range map[string]string{
		"a": dir + sep + "a", "a/": dir + sep + "a" + sep, "a/.": dir + sep + "a" + sep + ".",
		".": dir + sep + ".", "": dir, "./a/*.txt": dir + sep + "a" + sep + "*.txt",
	} {
		got, err := scpPathAbs(in)
		require.NoError(t, err)
		require.Equal(t, want, got, in)
	}
}

func TestSCPTreeReport(t *testing.T) {
	require.NoError(t, scpTreeReport(scpDirUpload, dmsgscp.TreeResult{Files: 2, Skipped: []string{"l"}}))
	require.ErrorContains(t, scpTreeReport(scpDirUpload, dmsgscp.TreeResult{Files: 2, Failed: []string{"x: y"}}), "1 not copied")
}
