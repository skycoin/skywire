//go:build !android && !(js && wasm)

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/webdav.go c4-vis-cli
//
// The peer's files as a WebDAV drive, which Windows and macOS mount as a network drive.
package cliptyfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"

	"github.com/spf13/cobra"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/ptyfswebdav"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	webdavAddr  string
	webdavDebug bool
)

func webdavFlagsAdd(cmd *cobra.Command) {
	mountDialFlagsAdd(cmd)
	cmd.Flags().StringVar(&webdavAddr, "addr", "127.0.0.1:0", "local address of the drive, on this computer only; port 0 picks a free one")
	cmd.Flags().BoolVar(&webdavDebug, "debug", false, "print every request of the drive")
}

var webdavCmd = &cobra.Command{
	Use:   "webdav <pk>[@<host>:<port>]",
	Short: "Serve a peer visor's filesystem as a WebDAV drive on this computer",
	Long: `webdav serves the peer's files at an address on this computer until
Ctrl-C and prints the address. Any program that opens a WebDAV address can use
it, such as a file manager. It needs no FUSE. The target, the transports and the
access rules are those of 'pty fs mount'.

The address holds a random secret and changes at every start. Do not share it,
as every program on this computer that knows it can use the files.

Examples:
  skywire cli pty fs webdav <pk>
  skywire cli pty fs webdav <pk> --remote-root /srv --ro
  curl http://127.0.0.1:<port>/<secret>/etc/hostname`,
	Args:                  cobra.ExactArgs(1),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return webdavTargetRun(cmd, args[0], func(ctx context.Context, url, peer string) error {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), url); err != nil {
				return err
			}
			cmdutil.Eprintf("ptyfs: serving %s until Ctrl-C\n", peer) //nolint:errcheck
			<-ctx.Done()
			return nil
		})
	},
}

func webdavCommandAdd() {
	webdavFlagsAdd(webdavCmd)
	RootCmd.AddCommand(webdavCmd)
}

// webdavTargetRun serves the files of the peer the command line names while use runs.
func webdavTargetRun(cmd *cobra.Command, target string, use func(ctx context.Context, url, peer string) error) error {
	if err := mountRemoteUserCheck(); err != nil {
		return err
	}
	target, err := clirpc.VisorTargetKeyed(cmd.Flags(), target)
	if err != nil {
		return err
	}
	transport, rest, err := mountTransportResolve(target, cmd.Flags().Changed("transport"))
	if err != nil {
		return err
	}
	ctx, cancel := cmdutil.SignalContext(cmd.Context(), nil)
	defer cancel()
	d, err := mountDialResolve(ctx, cmd, transport, rest)
	if err != nil {
		return err
	}
	defer d.stop()
	m := visorconfig.PtyFsMount{PK: d.pk, Dir: "/", RemoteRoot: mountRemoteRoot, ReadOnly: mountReadOnly, Transport: transport}
	return webdavRun(ctx, m, d.dial, func(ctx context.Context, url string) error {
		return use(ctx, url, fmt.Sprintf("%s (remote-root=%s)", d.display, mountRemoteRootOf(m)))
	})
}

// webdavRun serves m as a drive while use runs. It connects to the peer first,
// so an error shows at once.
func webdavRun(ctx context.Context, m visorconfig.PtyFsMount, dial func() (io.ReadWriteCloser, error), use func(ctx context.Context, url string) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	provider := ptyfsdocuments.NewProviderUnbounded()
	added := make(chan struct{}, 1)
	provider.RootsChangedNotify(func() {
		select {
		case added <- struct{}{}:
		default:
		}
	})
	rootEnded := make(chan error, 1)
	go func() { rootEnded <- provider.RootRun(ctx, m, dial) }()
	select {
	case <-added:
	case err := <-rootEnded:
		return err
	}
	defer func() {
		cancel()
		<-rootEnded //nolint:errcheck // nil once ctx ended
	}()

	rootID := ptyfsdocuments.RootID(m.Dir)
	if _, err := provider.Children(rootID + "/"); err != nil && !errors.Is(err, ptyfsdocuments.ErrLoading) {
		return err
	}
	l, err := ptyfswebdav.Listen(webdavAddr)
	if err != nil {
		return fmt.Errorf("ptyfs: %w", err)
	}
	drive := ptyfswebdav.NewDrive(provider, rootID, m.ReadOnly)
	drive.Logger = webdavRequestLog
	served := make(chan error, 1)
	go func() {
		served <- drive.Serve(ctx, l)
		cancel()
	}()
	err = use(ctx, drive.URL(l.Addr()))
	cancel()
	return errors.Join(err, <-served)
}

// webdavRequestLog prints failed requests, or all with --debug. File managers
// ask for many files that do not exist, which is no failure.
func webdavRequestLog(r *http.Request, err error) {
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, context.Canceled):
		cmdutil.Eprintf("ptyfs: %s %q: %v\n", r.Method, r.URL.Path, err) //nolint:errcheck
	case webdavDebug:
		cmdutil.Eprintf("ptyfs: %s %q\n", r.Method, r.URL.Path) //nolint:errcheck
	}
}
