// Package clipty cmd/skywire-cli/commands/pty/sftp_server.go c4-vis-cli
package clipty

import (
	"context"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/pty"
)

var sftpServerRoot string

// sftpServerCmd serves one sftp session on stdin and stdout. A visor running
// as root starts it as a key's user (pty.key_access), so it is hidden.
var sftpServerCmd = &cobra.Command{
	Use:    "sftp-server",
	Short:  "Serve one sftp session on stdin and stdout",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		return pty.SftpServe(ctx, stdioPipe{Reader: os.Stdin, Writer: os.Stdout}, sftpServerRoot)
	},
}

func sftpServerSetup() {
	sftpServerCmd.Flags().StringVar(&sftpServerRoot, "root", "", "serve only this folder, as /")
}

// stdioPipe joins stdin and stdout into the one stream sftp serves.
type stdioPipe struct {
	io.Reader
	io.Writer
}

func (stdioPipe) Close() error {
	_ = os.Stdin.Close() //nolint:errcheck
	return os.Stdout.Close()
}
