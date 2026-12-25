package maincmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/0magnet/rsync"
	"github.com/0magnet/rsync/internal/filter"
	"github.com/0magnet/rsync/internal/progress"
	"github.com/0magnet/rsync/internal/receiver"
	"github.com/0magnet/rsync/internal/restrict"
	"github.com/0magnet/rsync/internal/rsyncopts"
	"github.com/0magnet/rsync/internal/rsyncos"
	"github.com/0magnet/rsync/internal/rsyncstats"
	"github.com/0magnet/rsync/internal/rsyncwire"
	"github.com/0magnet/rsync/internal/sender"
	"github.com/google/shlex"
)

// rsync/main.c:start_client
func rsyncMain(ctx context.Context, osenv *rsyncos.Env, opts *rsyncopts.Options, sources []string, dest string) (*rsyncstats.TransferStats, error) {
	if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
		osenv.Logf("dest: %q, sources: %q", dest, sources)
		osenv.Logf("opts: %+v", opts)
	}
	// Guaranteed to be non-empty by caller of rsyncMain().
	src := sources[0]

	if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
		osenv.Logf("processing src=%s", src)
	}
	daemonConnection := 0 // no daemon
	host, path, port, err := checkForHostspec(src)
	if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
		osenv.Logf("host=%q, path=%q, port=%d, err=%v", host, path, port, err)
	}
	if err != nil && dest == "" {
		// List a local folder: the other end of the pipe sends it.
		host, path, port = "", src, 0
		opts.SetLocalServer()
	} else if err != nil {
		// source is local, check dest arg
		opts.SetSender()
		// TODO: remote_argv == "."?
		host, path, port, err = checkForHostspec(dest)
		if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
			osenv.Logf("host=%q, path=%q, port=%d, err=%v", host, path, port, err)
		}
		if path == "" {
			if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
				osenv.Logf("source and dest are both local!")
			}
			host = ""
			port = 0
			path = dest
			opts.SetLocalServer()
		} else {
			// dest is remote
			if port != 0 {
				if opts.ShellCommand() != "" {
					daemonConnection = 1 // daemon via remote shell
				} else {
					daemonConnection = -1 // daemon via socket
				}
			}
		}
	} else {
		// source is remote
		if port != 0 {
			if opts.ShellCommand() != "" {
				daemonConnection = 1 // daemon via remote shell
			} else {
				daemonConnection = -1 // daemon via socket
			}
		}
	}

	// TODO: if opts.AmSender(), verify extra source args have no hostspec
	var roDirs, rwDirs []string
	other := dest
	if other != "" {
		if !opts.Sender() || opts.LocalServer() {
			// dest is local
			if err := os.MkdirAll(other, 0755); err != nil {
				return nil, err
			}
		}
	}
	paths := []string{other}
	if opts.Sender() {
		// source is local
		// other = src
		paths = sources
		roDirs = sources
		if opts.LocalServer() {
			// source and dest are both local
			rwDirs = []string{dest}
		}
	} else {
		if other != "" {
			rwDirs = paths
		}
	}

	if daemonConnection < 0 {
		stats, err := socketClient(ctx, osenv, opts, host, path, port, paths, roDirs, rwDirs)
		if err != nil {
			return nil, err
		}
		return stats, nil
	}

	machine := host
	user := ""
	if idx := strings.IndexByte(machine, '@'); idx > -1 {
		user = machine[:idx]
		machine = machine[idx+1:]
	}
	rc, wc, err := doCmd(osenv, opts, machine, user, path, daemonConnection)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	defer wc.Close()
	stop := context.AfterFunc(ctx, func() {
		rc.kill()
		wc.Close()
		rc.Close()
	})
	defer stop()
	conn := &readWriteCloser{
		r: rc,
		w: wc,
		c: wc,
	}

	if osenv.Restrict() {
		if err := restrict.MaybeFileSystem(roDirs, rwDirs); err != nil {
			return nil, err
		}
	}

	negotiate := true
	if daemonConnection != 0 {
		done, err := StartInbandExchange(osenv, opts, conn, path)
		if err != nil {
			return nil, err
		}
		if done {
			return nil, nil
		}
		negotiate = false // already done
	}
	stats, err := ClientRun(osenv, opts, conn, paths, negotiate)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		// The other side ended first, so its status says more.
		wc.Close()
		if otherErr := rc.Close(); otherErr != nil {
			err = fmt.Errorf("the other side ended early: %w", otherErr)
		}
	}
	if err != nil {
		return nil, err
	}
	wc.Close()
	if err := rc.Close(); err != nil {
		return nil, fmt.Errorf("the other side reported a problem: %v", err)
	}
	return stats, nil
}

// rsync/main.c:do_cmd
func doCmd(osenv *rsyncos.Env, opts *rsyncopts.Options, machine, user, path string, daemonConnection int) (*serverOutput, io.WriteCloser, error) {
	if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
		osenv.Logf("doCmd(machine=%q, user=%q, path=%q, daemonConnection=%d)",
			machine, user, path, daemonConnection)
	}
	var args []string
	if !opts.LocalServer() {
		cmd := opts.ShellCommand()
		if cmd == "" {
			cmd = "ssh"
			if e := os.Getenv("RSYNC_RSH"); e != "" {
				cmd = e
			}
		}

		// We use shlex.Split(), whereas rsync implements its own shell-style-like
		// parsing. The nuances likely don’t matter to any users, and if so, users
		// might prefer shell-style parsing.
		//
		// On Windows, double the backslashes first: shlex treats "\" as an escape
		// character, which would otherwise mangle a native "-e C:\path\rsync.exe"
		// into "C:pathrsync.exe".
		if runtime.GOOS == "windows" {
			cmd = strings.ReplaceAll(cmd, `\`, `\\`)
		}
		var err error
		args, err = shlex.Split(cmd)
		if err != nil {
			return nil, nil, err
		}

		if user != "" && daemonConnection == 0 /* && !dashlset */ {
			args = append(args, "-l", user)
		}

		args = append(args, machine)

		args = append(args, "rsync") // TODO: flag
	} else {
		// NOTE: tridge rsync will fork and run child_main(), we call Main() in
		// a separate goroutine below.
		args = append(args, os.Args[0])
	}

	if daemonConnection > 0 {
		args = append(args, "--server", "--daemon")
	} else {
		args = append(args, opts.ServerOptions()...)
	}
	args = append(args, ".")

	if daemonConnection == 0 {
		args = append(args, path)
	}

	if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
		osenv.Logf("args: %q", args)
	}

	if opts.LocalServer() {
		stdinrd, stdinwr := io.Pipe()
		stdoutrd, stdoutwr := io.Pipe()
		done := make(chan error, 1)
		go func() {
			defer stdinrd.Close()
			defer stdoutwr.Close()
			osenv := &rsyncos.Env{
				Stdin:  stdinrd,
				Stdout: stdoutwr,
				Stderr: os.Stderr,
				// If this transfer restricts file system access, all goroutines
				// (including the other end of the connection) are affected.
				DontRestrict: true,
			}
			_, err := Main(context.Background(), osenv, args, nil)
			done <- err
		}()
		return localOutput(stdoutrd, done), stdinwr, nil
	}

	ssh := exec.Command(args[0], args[1:]...)
	wc, err := ssh.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	rc, err := ssh.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	ssh.Stderr = osenv.Stderr
	if err := ssh.Start(); err != nil {
		return nil, nil, err
	}

	return processOutput(ssh, rc), wc, nil
}

// rsync/main.c:client_run
func ClientRun(osenv *rsyncos.Env, opts *rsyncopts.Options, conn io.ReadWriteCloser, paths []string, negotiate bool) (*rsyncstats.TransferStats, error) {
	mrd := &rsyncwire.MultiplexReader{
		Env:    osenv,
		Reader: conn,
	}
	stats, err := clientRun(osenv, opts, conn, mrd, paths, negotiate)
	if stats != nil && opts.Verbose() {
		sent, received := stats.Written, stats.Read
		if !opts.Sender() {
			// These are the numbers of the server.
			sent, received = received, sent
		}
		fmt.Fprintf(osenv.Stdout, "\nsent %d bytes  received %d bytes  total size %d\n", sent, received, stats.Size)
	}
	if err == nil && mrd.Problems > 0 {
		return stats, errors.New("some files were not transferred, see the messages above")
	}
	return stats, err
}

func clientRun(osenv *rsyncos.Env, opts *rsyncopts.Options, conn io.ReadWriteCloser, mrd *rsyncwire.MultiplexReader, paths []string, negotiate bool) (*rsyncstats.TransferStats, error) {
	crd := &rsyncwire.CountingReader{R: conn}
	cwr := &rsyncwire.CountingWriter{W: conn}
	c := &rsyncwire.Conn{
		Reader: crd,
		Writer: cwr,
	}

	if negotiate {
		if err := c.WriteInt32(rsync.ProtocolVersion); err != nil {
			return nil, err
		}
		remoteProtocol, err := c.ReadInt32()
		if err != nil {
			return nil, err
		}
		if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
			osenv.Logf("remote protocol: %d", remoteProtocol)
		}
	}

	seed, err := c.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("reading seed: %v", err)
	}

	// TODO: rearchitect such that our buffer can be smaller than the largest
	// rsync message size
	rd := bufio.NewReaderSize(mrd, 256*1024)
	// Update crd to track the multiplexed reader,
	// but copy the number of bytes read.
	crd = &rsyncwire.CountingReader{
		R: struct {
			io.Reader
			io.Closer
		}{
			Reader: rd,
			Closer: conn,
		},
		BytesRead: crd.BytesRead,
	}
	c.Reader = crd

	rules, err := filter.Parse(opts.FilterRules())
	if err != nil {
		return nil, err
	}

	if opts.Sender() {
		st := &sender.Transfer{
			Logger:   osenv.Logger(),
			Opts:     opts,
			Conn:     c,
			Seed:     seed,
			Env:      osenv,
			Progress: progress.NewPrinter(osenv.Stdout, time.Now),
		}
		if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
			osenv.Logf("sender(paths=%q)", paths)
		}

		// Turn relative paths like ./gcexportdata or bin/gcexportdata
		// into absolute paths so that we can call Transfer.Do()
		// with modPath="/" below.
		for idx, path := range paths {
			// Trailing slashes are meaningful to rsync,
			// so preserve a trailing slash across filepath.Abs.
			hasTrailingSlash := strings.HasSuffix(path, "/")
			abs, err := filepath.Abs(path)
			if err != nil {
				return nil, err
			}
			paths[idx] = abs
			if hasTrailingSlash {
				paths[idx] += "/"
			}
		}

		// The receiver wants the rules only to know what not to delete.
		if opts.DeleteMode() {
			if err := filter.Send(c, opts.FilterRules()); err != nil {
				return nil, err
			}
		}

		stats, err := st.Do(crd, cwr, rsync.FileSystemRoot, paths, rules)
		if err != nil {
			return nil, err
		}
		return stats, nil
	}

	if len(paths) != 1 {
		return nil, fmt.Errorf("BUG: expected exactly one path, got %q", paths)
	}

	rt := &receiver.Transfer{
		Logger: osenv.Logger(),
		Opts: &receiver.TransferOpts{
			Verbose:  opts.Verbose(),
			DryRun:   opts.DryRun(),
			Progress: opts.Progress(),

			DeleteMode:        opts.DeleteMode(),
			UpdateOnly:        opts.UpdateOnly(),
			PreserveGid:       opts.PreserveGid(),
			PreserveUid:       opts.PreserveUid(),
			PreserveLinks:     opts.PreserveLinks(),
			PreservePerms:     opts.PreservePerms(),
			PreserveDevices:   opts.PreserveDevices(),
			PreserveSpecials:  opts.PreserveSpecials(),
			PreserveTimes:     opts.PreserveMTimes(),
			PreserveHardlinks: opts.PreserveHardLinks(),
			IgnoreTimes:       opts.IgnoreTimes(),
			AlwaysChecksum:    opts.AlwaysChecksum(),
			DoFsync:           opts.DoFsync(),
			KeepPartial:       opts.KeepPartial(),
			SparseFiles:       opts.SparseFiles(),

			InfoGTE:  opts.InfoGTE,
			DebugGTE: opts.DebugGTE,
		},
		Dest:     paths[0],
		Filter:   rules,
		Env:      osenv,
		Conn:     c,
		Seed:     seed,
		Progress: progress.NewPrinter(osenv.Stdout, time.Now),
	}
	if opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
		osenv.Logf("receiving to dest=%s", rt.Dest)
	}
	if rt.Dest == "" {
		// just listing modules, not transferring anything
	} else {
		if err := os.MkdirAll(rt.Dest, 0755); err != nil {
			return nil, fmt.Errorf("cannot make the destination: %v", err)
		}
		rt.DestRoot, err = os.OpenRoot(rt.Dest)
		if err != nil {
			return nil, fmt.Errorf("OpenRoot(dest=%s): %v", rt.Dest, err)
		}
		defer rt.DestRoot.Close()
		if osenv.Restrict() {
			if err := restrict.MaybeFileSystem(nil, []string{rt.Dest}); err != nil {
				return nil, fmt.Errorf("landlock: %v", err)
			}
		}
	}

	if err := filter.Send(c, opts.FilterRules()); err != nil {
		return nil, err
	}

	if opts.DebugGTE(rsyncopts.DEBUG_RECV, 1) {
		osenv.Logf("exclusion list sent")
	}

	// receive file list
	if opts.DebugGTE(rsyncopts.DEBUG_FLIST, 1) {
		osenv.Logf("receiving file list")
	}
	fileList, err := rt.ReceiveFileList()
	if err != nil {
		return nil, err
	}
	if opts.DebugGTE(rsyncopts.DEBUG_FLIST, 2) {
		osenv.Logf("received %d names", len(fileList))
	}

	return rt.Do(c, fileList, false)
}

func clientMain(ctx context.Context, osenv *rsyncos.Env, opts *rsyncopts.Options, remaining []string) (*rsyncstats.TransferStats, error) {
	if len(remaining) == 0 {
		// help goes to stderr when no arguments were specified
		fmt.Fprintln(osenv.Stderr, opts.Help())
		return nil, fmt.Errorf("rsync error: syntax or usage error")
	}
	if len(remaining) == 1 {
		// Usages with just one SRC arg and no DEST arg list the source files
		// instead of copying.
		dest := ""
		sources := remaining
		return rsyncMain(ctx, osenv, opts, sources, dest)
	}
	dest := remaining[len(remaining)-1]
	sources := remaining[:len(remaining)-1]
	return rsyncMain(ctx, osenv, opts, sources, dest)
}
