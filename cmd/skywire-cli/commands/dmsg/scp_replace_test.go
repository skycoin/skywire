package clidmsg

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

func TestSCPReplaceAsk(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	ask := func(input string) (replace bool) {
		root := &cobra.Command{Use: "test", RunE: func(*cobra.Command, []string) error {
			var err error
			replace, err = scpReplaceAsk(scpDirDownload, file)
			return err
		}}
		require.Zero(t, cmdutil.RunEnv(context.Background(), nil, root, []string{}, strings.NewReader(input), io.Discard, io.Discard))
		return replace
	}
	require.True(t, ask(""), "no file, no question")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.True(t, ask("y\n"))
	require.False(t, ask("n\n"))
	require.False(t, ask("\n"))
	require.False(t, ask(""))
	_, err := scpReplaceAsk(scpDirUpload, file)
	require.Error(t, err)
}
