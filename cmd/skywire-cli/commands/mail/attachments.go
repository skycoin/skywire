// Package climail cmd/skywire-cli/commands/mail/attachments.go c4-vis-cli
package climail

import (
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/pkg/skymail"
)

var attachmentCmd = &cobra.Command{
	Use:   "attachment <id> <n>",
	Short: "Save attachment n of a message",
	Long: `Save attachment n of a message, numbered as "mail read" lists them.

It is written to a new file named after the attachment in the current
directory unless -o names another, which may exist already; "-o -" writes it to stdout. With
--json the attachment is printed with its data base64-encoded.`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		n, err := strconv.Atoi(args[1])
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("attachment number: %w", err))
		}
		a, err := mailClient(cmd).MailAttachment(folderOf(cmd, attSent, attOutbox), args[0], n)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if jsonOut, _ := cmd.Flags().GetBool(internal.JSONString); jsonOut { //nolint:errcheck
			internal.PrintOutput(cmd.Flags(), a, "")
			return
		}
		out := attOut
		if out == "" {
			out = safeName(a.Name)
		}
		if out == "-" {
			_, _ = cmdutil.Stdout().Write(a.Data) //nolint:errcheck
			return
		}
		if err := attachmentWrite(out, a.Data, attOut != ""); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		cmdutil.Printf("wrote %s (%d bytes)\n", out, len(a.Data))
	},
}

// attachmentWrite saves an attachment. Only a file the user named may exist already, as the
// other names come from the sender.
func attachmentWrite(path string, data []byte, overwrite bool) error {
	mode := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if overwrite {
		mode = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, mode, 0o600) //nolint:gosec
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists already, name another file with -o", path)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// safeName keeps only the last element of a name a sender chose, without leading dots, so
// an attachment is no hidden file and stays inside the current directory.
func safeName(name string) string {
	name = strings.TrimLeft(path.Base(strings.ReplaceAll(name, "\\", "/")), ".")
	name = strings.ReplaceAll(name, ":", "_") // names a drive or a stream on Windows
	if name == "" || name == "/" {
		return "attachment"
	}
	return name
}

// readAttachments loads --attach files.
func readAttachments(files []string) ([]skymail.OutgoingAttachment, error) {
	var out []skymail.OutgoingAttachment
	for _, p := range files {
		data, err := os.ReadFile(p) //nolint:gosec // the user named it
		if err != nil {
			return nil, err
		}
		out = append(out, skymail.OutgoingAttachment{
			Name: filepath.Base(p), ContentType: mime.TypeByExtension(filepath.Ext(p)), Data: data,
		})
	}
	return out, nil
}
