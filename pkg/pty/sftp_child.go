// Package pty pkg/pty/sftp_child.go c3-vis-pty
package pty

import (
	"context"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"

	"github.com/skycoin/skywire/pkg/logging"
)

// errSftpChildMissing refuses a key with a user when no child command is set.
var errSftpChildMissing = errors.New("this visor has no command to serve files as another user")

// SftpChildCommandSet sets the command that serves one sftp session on its
// stdin and stdout, such as {"/opt/skywire/bin/skywire", "cli", "pty",
// "sftp-server"}. The host runs it as a key's user, adding --root when the
// key has a folder. The binary must be executable by that user.
func (h *Host) SftpChildCommandSet(argv []string) {
	h.keyAccessMu.Lock()
	h.sftpChildArgv = append([]string(nil), argv...)
	h.keyAccessMu.Unlock()
}

func (h *Host) sftpChildCommand() []string {
	h.keyAccessMu.RLock()
	defer h.keyAccessMu.RUnlock()
	return append([]string(nil), h.sftpChildArgv...)
}

// sftpChildServe serves one sftp session on conn from a child process that
// runs as user, so the files it reaches are the ones user may reach.
func (h *Host) sftpChildServe(ctx context.Context, log logging.FieldLogger, conn net.Conn, root string, user *runAs) error {
	argv := h.sftpChildCommand()
	if len(argv) == 0 {
		_ = conn.Close() //nolint:errcheck
		return errSftpChildMissing
	}
	return h.childServe(ctx, log, conn, argv, root, user)
}

// childServe connects conn to the stdin and stdout of argv, run as user. A
// nil user is the one of the visor.
func (h *Host) childServe(ctx context.Context, log logging.FieldLogger, conn net.Conn, argv []string, root string, user *runAs) error {
	defer conn.Close() //nolint:errcheck
	args := argv[1:]
	if root != "" {
		args = append(args, "--root", root)
	}
	cmd := exec.CommandContext(ctx, argv[0], args...) //nolint:gosec // the visor's own binary
	if user != nil {
		cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin"}
	}
	user.apply(cmd)
	var stderr capBuffer
	stderr.cap = 4096
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_, _ = io.Copy(stdin, conn) //nolint:errcheck
		_ = stdin.Close()           //nolint:errcheck
	}()
	_, _ = io.Copy(conn, stdout) //nolint:errcheck
	if err := cmd.Wait(); err != nil && ctx.Err() == nil {
		log.WithError(err).WithField("stderr", strings.TrimSpace(string(stderr.bytes()))).
			Warn("The child process that serves files ended with an error.")
		return err
	}
	return nil
}
