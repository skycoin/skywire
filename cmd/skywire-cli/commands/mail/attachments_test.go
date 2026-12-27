// Package climail cmd/skywire-cli/commands/mail/attachments_test.go c4-vis-cli
package climail

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAttachmentNames(t *testing.T) {
	for name, want := range map[string]string{
		".bashrc": "bashrc", "../../etc/passwd": "passwd", `C:\a\b.txt`: "b.txt", "": "attachment", "..": "attachment", "/": "attachment", "a.b": "a.b", "C:b.txt": "C_b.txt",
	} {
		require.Equal(t, want, safeName(name), name)
	}
}

func TestAttachmentWriteKeepsExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.txt")
	require.NoError(t, attachmentWrite(path, []byte("mine"), false))
	require.Error(t, attachmentWrite(path, []byte("theirs"), false))
	got, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "mine", string(got))
	require.NoError(t, attachmentWrite(path, []byte("new"), true))
	got, err = os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "new", string(got))
}
