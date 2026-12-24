// Package clidmsg cmd/skywire-cli/commands/dmsg/scp_replace.go c4-vis-cli
package clidmsg

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// scpReplaceAsk asks whether a download may replace localPath, when a file is
// there. The other side does not say what it has, so an upload cannot ask.
func scpReplaceAsk(direction scpDirection, localPath string) (replace bool, err error) {
	if direction == scpDirUpload {
		return false, errors.New("scp: --interactive works for a download only, the other side does not say which files it has")
	}
	if _, err := os.Stat(localPath); errors.Is(err, fs.ErrNotExist) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	cmdutil.Eprintf("%s exists. Replace it? [y/N] ", localPath)
	answer, err := bufio.NewReader(cmdutil.Stdin()).ReadString('\n')
	if err != nil && answer == "" {
		return false, nil // no answer is a no
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}
