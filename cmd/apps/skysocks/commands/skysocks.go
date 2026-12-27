// Package commands cmd/apps/skysocks/commands/skysocks.go c4-app-proxy
package commands

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/0magnet/calvin"
	ipc "github.com/0magnet/golang-ipc"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skysocks"
)

const (
	netType = appnet.TypeSkynet
)

// options holds the flags of one run. The visor can run several instances in one
// process, so each run needs its own.
type options struct {
	whitelist string
	appPort   uint16
}

var opts options

func (o *options) bind(fs *pflag.FlagSet) {
	fs.StringVar(&o.whitelist, "whitelist", "", "comma-separated list of public keys allowed to connect (empty = allow all)")
	fs.Uint16Var(&o.appPort, "port", 0, "routing port for communication between app and visor")
}

func init() {
	opts.bind(RootCmd.Flags())
	launcher.RegisterApp("skysocks", RunSkysocks)
	launcher.RegisterAppFlags("skysocks", RootCmd.Flags())
}

// RootCmd is the root command for skysocks
var RootCmd = &cobra.Command{
	Use:                   "skysocks",
	Short:                 "skywire socks5 proxy server application",
	Long:                  calvin.AsciiFont("skysocks"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(_ *cobra.Command, args []string) {
		ctx := context.Background()
		if err := RunSkysocks(ctx, args); err != nil {
			cmdutil.Fatal(err)
		}
	},
}

// RunSkysocks runs the skysocks server app logic.
func RunSkysocks(ctx context.Context, args []string) error {
	// Parse flags when called via internal launcher
	o := opts
	if len(args) > 0 {
		o = options{}
		fs := pflag.NewFlagSet("skysocks", pflag.ContinueOnError)
		o.bind(fs)
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("failed to parse flags: %w", err)
		}
	}

	appCl := app.NewClient(nil)
	defer appCl.Close()

	appCl.Log().Infof("Build info: %s", buildinfo.Version())

	// Parse whitelist
	var whitelistPKs []cipher.PubKey
	if o.whitelist != "" {
		for pkStr := range strings.SplitSeq(o.whitelist, ",") {
			pkStr = strings.TrimSpace(pkStr)
			if pkStr == "" {
				continue
			}
			var pk cipher.PubKey
			if err := pk.UnmarshalText([]byte(pkStr)); err != nil {
				appCl.Log().Errorf("Invalid whitelist public key %s: %v", pkStr, err)
				appCl.SetErrorOrLog(err)
				return err
			}
			whitelistPKs = append(whitelistPKs, pk)
		}
	}

	srv, err := skysocks.NewServer(whitelistPKs, appCl)
	if err != nil {
		appCl.SetErrorOrLog(err)
		appCl.Log().Errorf("Failed to create a new server: %v", err)
		return err
	}

	port := appCl.Config().RoutingPort
	if o.appPort != 0 {
		port = routing.Port(o.appPort)
		appCl.SetAppPortOrLog(port)
	}

	l, err := appCl.Listen(netType, port)
	if err != nil {
		appCl.SetErrorOrLog(err)
		appCl.Log().Errorf("Error listening network %v on port %d: %v", netType, port, err)
		return err
	}

	appCl.Log().Info("Starting serving proxy server")

	if runtime.GOOS == "windows" {
		ipcClient, err := ipc.StartClient(skyenv.SkysocksName, nil)
		if err != nil {
			appCl.SetErrorOrLog(err)
			appCl.Log().Errorf("Error creating ipc server for skysocks: %v", err)
			return err
		}
		go srv.ListenIPC(ipcClient)
	} else {
		termCh := make(chan os.Signal, 1)
		signal.Notify(termCh, os.Interrupt)
		defer signal.Stop(termCh)
		served := make(chan struct{})
		defer close(served)

		go func() {
			select {
			case <-termCh:
			case <-served:
				return
			}

			if err := srv.Close(); err != nil {
				appCl.Log().Errorf("Error closing server: %v", err)
			}
		}()
	}
	defer appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)

	serveCh := make(chan error, 1)
	go func() {
		serveCh <- srv.Serve(l)
	}()

	select {
	case err := <-serveCh:
		if err != nil {
			appCl.Log().Errorf("Serve error: %v", err)
			return err
		}
	case <-ctx.Done():
		if err := srv.Close(); err != nil {
			return err
		}
	}

	return nil
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
