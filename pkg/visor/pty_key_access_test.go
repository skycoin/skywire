package visor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestPtyKeyAccessConvertAndCheck(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	folder := t.TempDir()
	ok := []visorconfig.PtyKeyAccess{{PK: pk, Root: folder}, {PK: pk}}
	require.NoError(t, pty.KeyAccessCheck(ptyKeyAccessOf(ok)))
	bad := []visorconfig.PtyKeyAccess{{PK: pk, Root: "srv/share"}}
	require.Error(t, pty.KeyAccessCheck(ptyKeyAccessOf(bad)))
	converted := ptyKeyAccessOf([]visorconfig.PtyKeyAccess{{PK: pk, Root: folder, User: "alice"}})
	require.Equal(t, []pty.KeyAccess{{PK: pk, Root: folder, User: "alice"}}, converted)
	require.Equal(t, []string{"cli", "pty", "sftp-server"}, ptySftpChildCommand()[1:])
}
