//go:build !(js && wasm)

// Package clirsync cmd/skywire-cli/commands/rsync/server.go c4-vis-cli
package clirsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/0magnet/rsync/rsyncd"
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/pty"
)

var serverRoot string

// ServerCmd serves one rsync stream on stdin and stdout. The pty host of a
// visor starts it, so it is hidden.
var ServerCmd = &cobra.Command{
	Use:    "rsync-server",
	Short:  "Serve one rsync stream on stdin and stdout",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return serve(runContext(cmd), stdioPipe{Reader: os.Stdin, Writer: os.Stdout}, serverRoot)
	},
}

// ServerSetup adds the flags of ServerCmd.
func ServerSetup() {
	ServerCmd.Flags().StringVar(&serverRoot, "root", "", "serve only this folder, as /")
}

type stdioPipe struct {
	io.Reader
	io.Writer
}

func (stdioPipe) Close() error {
	_ = os.Stdin.Close() //nolint:errcheck
	return os.Stdout.Close()
}

// serve runs the server side of rsync for the client on conn. A root limits it
// to that folder.
func serve(ctx context.Context, conn io.ReadWriteCloser, root string) error {
	stream, request, err := pty.AcceptRsync(conn)
	if err != nil {
		return err
	}
	return stream.Finish(serveRequest(ctx, stream, request, root))
}

func serveRequest(ctx context.Context, stream *pty.RsyncStream, request pty.RsyncRequest, root string) error {
	if err := serverOptionsCheck(request.Options); err != nil {
		return err
	}
	sender := slices.Contains(request.Options, "--sender")
	if !sender && len(request.Paths) != 1 {
		return errors.New("an upload has one destination")
	}
	var module *rsyncd.Module
	var paths []string
	var err error
	if root == "" {
		paths, err = homePaths(request.Paths, sender)
	} else {
		module = &rsyncd.Module{Name: "root", Path: root, Writable: true}
		paths, err = rootPaths(root, request.Paths, sender)
	}
	if err != nil {
		return err
	}
	server, err := rsyncd.NewServer(nil, rsyncd.DontRestrict(), rsyncd.WithStderr(stream.Messages()))
	if err != nil {
		return err
	}
	args := append(slices.Clone(request.Options), ".")
	return server.HandleConnArgs(ctx, rsyncd.NewConnection(stream, stream, "visor"), module, append(args, paths...))
}

// serverShortRe matches the joined short options that rsync sends to its server.
var serverShortRe = regexp.MustCompile(`^-[vunlogDtprcIS]+$`)

// serverOptionsCheck lets only the options of a copy through. Others could
// name files outside of the folder of a key, or start a daemon.
func serverOptionsCheck(options []string) error {
	if len(options) == 0 || options[0] != "--server" {
		return errors.New("the request is not for an rsync server")
	}
	for _, option := range options {
		switch option {
		case "--server", "--sender", "--delete", "--partial", "--fsync":
			continue
		}
		if !serverShortRe.MatchString(option) {
			return fmt.Errorf("this visor does not know the rsync option %q; it may need an update", option)
		}
	}
	return nil
}

// homePaths makes paths absolute, from the home folder of the user who runs
// this. Wildcards of a source are expanded here, as the shell of ssh would.
func homePaths(paths []string, sender bool) ([]string, error) {
	home, err := homeDir()
	if err != nil {
		return nil, err
	}
	var full []string
	for _, p := range paths {
		contents := p == "" || strings.HasSuffix(p, "/")
		switch {
		case p == "~":
			p = home
		case strings.HasPrefix(p, "~/"):
			p = filepath.Join(home, p[2:])
		case !filepath.IsAbs(p):
			p = filepath.Join(home, p)
		}
		matches := []string{p}
		if _, err := os.Lstat(p); err != nil && sender {
			if found, err := filepath.Glob(p); err == nil && len(found) > 0 {
				matches = found
			}
		}
		for _, match := range matches {
			if contents && !strings.HasSuffix(match, "/") {
				match += "/"
			}
			full = append(full, match)
		}
	}
	return full, nil
}

func homeDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil {
		return home, nil
	}
	account, err := user.Current()
	if err != nil {
		return "", fmt.Errorf("the home folder of this user: %w", err)
	}
	return account.HomeDir, nil
}

// rootPaths returns paths as they are inside root, which the client sees as /.
func rootPaths(root string, paths []string, sender bool) ([]string, error) {
	folder, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("the folder of this key: %w", err)
	}
	defer folder.Close() //nolint:errcheck
	var inside []string
	for _, p := range paths {
		contents := p == "" || strings.HasSuffix(p, "/")
		clean := path.Clean("/" + strings.TrimPrefix(p, "~"))
		matches := []string{clean}
		if _, err := folder.Lstat("." + clean); err != nil && sender {
			if found, err := fs.Glob(folder.FS(), clean[1:]); err == nil && len(found) > 0 {
				matches = matches[:0]
				for _, name := range found {
					matches = append(matches, "/"+name)
				}
			}
		}
		for _, match := range matches {
			if contents && match != "/" {
				match += "/"
			}
			inside = append(inside, match)
		}
	}
	return inside, nil
}
