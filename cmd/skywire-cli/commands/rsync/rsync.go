//go:build !(js && wasm)

// Package clirsync cmd/skywire-cli/commands/rsync/rsync.go c4-vis-cli
// `skywire cli rsync`: rsync between this machine and a visor, and an
// ordinary rsync for everything else.
package clirsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/0magnet/rsync/rsyncclient"
	"github.com/0magnet/rsync/rsynccmd"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// RootCmd is `skywire cli rsync`.
var RootCmd = &cobra.Command{
	Use:   "rsync [options] <src>... <dst>",
	Short: "Copy only what changed, to or from a visor or any rsync",
	Long: `rsync — make a copy of files and folders, and later send only what changed.

With a visor on one side, the copy goes over skywire:
  skywire cli rsync -a ./photos/ <pk>:photos/          (upload)
  skywire cli rsync -a prod02:logs/ ./logs/            (download, by name)
  skywire cli rsync -a ./site/ alice@<pk>:site/        (as the user alice)
  skywire cli rsync -a dmsg://<pk>:logs/ ./logs/       (over dmsg only)

Without one it is an ordinary rsync:
  skywire cli rsync -a ./photos/ /mnt/backup/photos/   (on this machine)
  skywire cli rsync -a ./site/ me@example.com:site/    (over ssh)
  skywire cli rsync -a rsync://example.com/pub/ ./pub/ (rsync server)

A name without a user is a visor when it is a contact (skywire cli contacts) or
the hostname of a visor attached to your hypervisor. Any other name goes to ssh.
-e ssh always uses ssh, and skynet:// or dmsg:// in front always uses skywire.

As with any rsync, a / at the end of the source means what is in the folder.
Without it the folder itself is copied. On the visor, a path that does not start
with / is in the home folder of the user that the files belong to.

Common options:
  -a, --archive          folders, links, permissions, times, owner and group
  -r, --recursive        folders
  -n, --dry-run          show what would be copied or deleted, and do nothing
  -u, --update           keep files that are newer at the destination
  -c, --checksum         compare the content, not the size and time
  -v, --verbose          say more
  -P                     show progress, and keep a file that was cut off
      --delete           delete at the destination what the source does not have
      --exclude=PATTERN  leave out matching files; --delete keeps them
      --include=PATTERN  do not leave out matching files
      --exclude-from=FILE, --include-from=FILE
  -e, --rsh=COMMAND      the remote shell to use
      --transport=NAME   auto (skynet, then dmsg), skynet or dmsg
      --rpc=ADDRESS      the local visor's RPC address

There is no compression (-z). The visor on the other side needs 1.3.139 or
newer and this visor's key in its pty whitelist. With pty.key_access it can
limit a key to one folder, or to one user. A key with a folder cannot set the
setuid, setgid and sticky bits.`,
	DisableFlagParsing:    true,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 || len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			return cmd.Help()
		}
		if slices.Contains(args, "--version") {
			cmdutil.Println("rsync of skywire, protocol version 27") //nolint:errcheck
			return nil
		}
		quiet := logging.New()
		quiet.SetOutput(io.Discard)
		ctx, cancel := cmdutil.SignalContext(runContext(cmd), quiet)
		defer cancel()
		// A server on stdin and stdout, for --rsync-path of another rsync.
		if slices.Contains(args, "--server") || slices.Contains(args, "--daemon") {
			return plainRun(ctx, args)
		}
		own, args, err := ownFlagsCut(args)
		if err != nil {
			return err
		}
		return run(ctx, cmd, own, args)
	},
}

func runContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// ownFlags are the options that rsync itself does not have.
type ownFlags struct {
	transport    string
	transportSet bool
}

// ownFlagsCut takes the options of skywire out of args.
func ownFlagsCut(args []string) (ownFlags, []string, error) {
	own := ownFlags{transport: internal.TransportAuto}
	var rest []string
	for len(args) > 0 {
		arg := args[0]
		if arg == "--" {
			rest = append(rest, args...)
			break
		}
		args = args[1:]
		name, value, joined := strings.Cut(arg, "=")
		if name != "--transport" && name != "--rpc" {
			rest = append(rest, arg)
			continue
		}
		if !joined {
			if len(args) == 0 {
				return own, nil, fmt.Errorf("rsync: %s needs a value", name)
			}
			value, args = args[0], args[1:]
		}
		if name == "--rpc" {
			clirpc.Addr = value
			continue
		}
		own.transport, own.transportSet = value, true
	}
	return own, rest, nil
}

func run(ctx context.Context, cmd *cobra.Command, own ownFlags, args []string) error {
	parsed, err := rsyncclient.New(args, rsyncclient.WithPaths(), rsyncclient.DontRestrict())
	if err != nil {
		return rsyncError(err)
	}
	// Run changes the slice it gets.
	job, err := visorJobOf(slices.Clone(parsed.Paths()), parsed.RemoteShell() != "", visorKeyLookup(cmd.Flags()))
	if err != nil {
		return err
	}
	if job == nil {
		if own.transportSet {
			return errors.New("rsync: --transport is for a visor, and none of the paths names one")
		}
		return plainRun(ctx, args)
	}
	return visorRun(ctx, own, args, parsed.Paths(), job)
}

// plainRun is an ordinary rsync: local, over ssh or with an rsync server.
func plainRun(ctx context.Context, args []string) error {
	c := rsynccmd.Command("rsync", args...)
	c.Stdin = io.NopCloser(cmdutil.Stdin())
	c.Stdout = writerNopCloser{cmdutil.Stdout()}
	c.Stderr = writerNopCloser{cmdutil.Stderr()}
	c.DontRestrict = true
	_, err := c.Run(ctx)
	return rsyncError(err)
}

type writerNopCloser struct{ io.Writer }

func (writerNopCloser) Close() error { return nil }

func rsyncError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("rsync: %w", err)
}

// visorRun copies between this machine and the visor of job. The files here
// are read and written as the user who runs the command, not as the visor.
func visorRun(ctx context.Context, own ownFlags, args, paths []string, job *visorJob) error {
	transport, err := internal.ResolveTransport(own.transport, own.transportSet, job.scheme)
	if err != nil {
		return fmt.Errorf("rsync: %w", err)
	}
	options := []rsyncclient.Option{
		rsyncclient.WithPaths(),
		rsyncclient.DontRestrict(),
		rsyncclient.WithStdout(writerNopCloser{cmdutil.Stdout()}),
		rsyncclient.WithStderr(writerNopCloser{cmdutil.Stderr()}),
	}
	if job.upload {
		options = append(options, rsyncclient.WithSender())
	}
	client, err := rsyncclient.New(args, options...)
	if err != nil {
		return rsyncError(err)
	}
	command := client.ServerCommandOptions("")
	request := pty.RsyncRequest{
		Options: command[:len(command)-2], // without the "." and the path
		Paths:   job.remotePaths,
	}
	stream, err := visorStreamOpen(transport, job, request)
	if err != nil {
		return rsyncError(err)
	}
	local := paths[len(paths)-1:]
	if job.upload {
		local = paths[:len(paths)-1]
	} else if len(paths) == 1 {
		local = []string{""} // only list what is there
	}
	_, err = client.Run(ctx, stream, local)
	remoteErr := stream.Finish(err)
	switch {
	case ctx.Err() != nil:
		return errors.New("rsync: stopped")
	case err != nil:
		return rsyncError(err)
	case remoteErr != nil:
		return fmt.Errorf("rsync: on the other visor: %w", remoteErr)
	}
	return nil
}

// visorStreamOpen starts rsync on the visor of job. auto tries skynet, then dmsg.
func visorStreamOpen(transport string, job *visorJob, request pty.RsyncRequest) (*pty.RsyncStream, error) {
	open := func(scheme byte) (*pty.RsyncStream, error) {
		conn, err := clirpc.BridgeConn(scheme, job.pk, skyenv.DmsgPtyPort)
		if err != nil {
			return nil, err
		}
		stream, err := pty.OpenRsyncConn(conn, job.user, request, cmdutil.Stderr())
		if err != nil {
			_ = conn.Close() //nolint:errcheck
			return nil, err
		}
		return stream, nil
	}
	switch transport {
	case internal.TransportSkynet:
		return open(clirpc.BridgeSchemePortSkynet)
	case internal.TransportDmsg:
		return open(clirpc.BridgeSchemeDmsg)
	case internal.TransportAuto:
	default:
		return nil, fmt.Errorf("unknown --transport %q: want auto, skynet or dmsg", transport)
	}
	stream, err := open(clirpc.BridgeSchemePortSkynet)
	if err == nil {
		return stream, nil
	}
	stream, dmsgErr := open(clirpc.BridgeSchemeDmsg)
	if dmsgErr != nil && dmsgErr.Error() == err.Error() {
		return nil, err
	}
	if dmsgErr != nil {
		return nil, fmt.Errorf("skynet: %w; dmsg: %w", err, dmsgErr)
	}
	return stream, nil
}
