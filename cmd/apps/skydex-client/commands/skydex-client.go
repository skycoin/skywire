// Package commands cmd/apps/skydex-client/commands/skydex-client.go c4-app-wallet
//
// Thin skywire wrapper around the SkyDEX trading client from the skycoin repo. It supplies a
// MarketDialer that dials the market's public key over appnet/dmsg through the visor.
package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging/logrusbridge"

	"github.com/0magnet/calvin"
	skydexclient "github.com/skycoin/skycoin/cmd/skydex-client/commands"
	skymarket "github.com/skycoin/skycoin/src/skydex/market"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/internal/skydex-client/app"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Events with one tag replace each other. Only a slow market dial or abnormal engine exit
// notify, since orders, trades and disconnects never reach this wrapper.
const (
	notifyTagMarket    = "skydex-market"
	notifyTagLifecycle = "skydex-lifecycle"
)

// options holds the flags of one run. The visor can run several instances in one
// process, so each run needs its own.
type options struct {
	// uiAddr is the localhost address the trading UI is served on.
	uiAddr string
	// port is the app routing port (source port for dmsg dials to the market).
	// 0 = use the visor-assigned routing port.
	port uint16
	// marketPK is the default market public key shown pre-filled in the UI's
	// connect screen. The client does NOT connect automatically.
	marketPK string
	// marketPort is the market's dmsg routing port the client dials. It must
	// match the market's --port; defaults to skyenv.SkydexMarketPort.
	marketPort uint16
	// passwordFile guards the trading UI, in skychat's "<hex-salt>:<hex-hash>" format. Empty,
	// the default, serves it ungated. See auth.go for who needs the gate.
	passwordFile string
}

var opts options

func (o *options) bind(fs *pflag.FlagSet) {
	fs.StringVar(&o.uiAddr, "addr", skyenv.SkydexClientAddr, "address to serve the trading UI on")
	fs.Uint16Var(&o.port, "port", 0, "routing port for communication between app and visor")
	fs.StringVar(&o.marketPK, "market-pk", "", "default skydex-market public key (pre-filled in the UI; not auto-connected)")
	fs.Uint16Var(&o.marketPort, "market-port", skyenv.SkydexMarketPort, "market dmsg routing port to dial (must match the market's --port)")
	fs.StringVar(&o.passwordFile, "password-file", "", "file holding the trading UI's basic-auth credential (empty = ungated)")
}

func init() {
	opts.bind(RootCmd.Flags())
	launcher.RegisterApp(skyenv.SkydexClientName, RunSkydexClient)
	launcher.RegisterAppFlags(skyenv.SkydexClientName, RootCmd.Flags())
}

// RootCmd is the root command for skydex-client.
var RootCmd = &cobra.Command{
	Use:                   "skydex-client",
	Short:                 "SkyDEX - Client (Skywire decentralized exchange trading UI)",
	Long:                  calvin.AsciiFont("skydex-client"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(_ *cobra.Command, args []string) {
		if err := RunSkydexClient(context.Background(), args); err != nil {
			cmdutil.Fatal(err)
		}
	},
}

// Execute executes the root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}

// appnetDialer is the skywire MarketDialer: it dials the market's public key
// over appnet/dmsg via the visor and wraps the connection in exchange framing.
type appnetDialer struct {
	appCl      *app.Client
	marketPort routing.Port
}

func (d appnetDialer) Dial(ref string) (*skymarket.Conn, error) {
	var pk cipher.PubKey
	if err := pk.UnmarshalText([]byte(ref)); err != nil {
		// Not notified, since the user is still on the connect form and the engine shows the error.
		return nil, errors.New("invalid market public key")
	}
	started := time.Now()
	raw, err := d.appCl.Dial(appnet.Addr{
		Net:    appnet.TypeDmsg,
		PubKey: pk,
		Port:   d.marketPort,
	})
	waited := time.Since(started)

	if err != nil {
		d.notifyIfUnwatched(waited, "Could not reach market "+shortPK(ref))
		return nil, fmt.Errorf("dial market: %w", err)
	}
	d.notifyIfUnwatched(waited, "Connected to market "+shortPK(ref))
	return skymarket.NewConn(raw), nil
}

// notifyAttentionWindow is how long a market dial must run before its outcome is notified.
// Before that the user is still watching the connect form, which shows the result.
const notifyAttentionWindow = 3 * time.Second

// notifyIfUnwatched publishes body only if the operation ran long enough that the user
// likely stopped watching. All market events share one tag, so a new one replaces the old.
func (d appnetDialer) notifyIfUnwatched(waited time.Duration, body string) {
	if waited < notifyAttentionWindow {
		return
	}
	d.appCl.NotifyOrLog("SkyDEX", body, notifyTagMarket)
}

// shortPK renders a market public key as a compact 8…4 label for a
// notification body — a full 66-char hex key is unreadable in a toast.
func shortPK(pk string) string {
	if len(pk) >= 14 {
		return pk[:8] + "…" + pk[len(pk)-4:]
	}
	return pk
}

// engineStopError is the reason shown for an engine that ended by itself. It
// logs its own fatal errors and then returns nil.
func engineStopError(err error) error {
	if err == nil {
		return errors.New("the trading UI stopped, the reason is in the log")
	}
	return fmt.Errorf("the trading UI stopped: %w", err)
}

// RunSkydexClient runs the skydex-client app: it serves the trading UI (from the
// skycoin engine) and dials the market over dmsg on demand.
func RunSkydexClient(ctx context.Context, args []string) error {
	o := opts
	if len(args) > 0 {
		o = options{}
		fs := pflag.NewFlagSet("skydex-client", pflag.ContinueOnError)
		o.bind(fs)
		if err := fs.Parse(args); err != nil {
			return err
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	appCl := app.NewClient()
	defer appCl.Close()

	appCl.LogInfo("Build info: %s", buildinfo.Version())
	appCl.SetStatusOrLog(appserver.AppDetailedStatusStarting)

	if o.port != 0 {
		appCl.Client.SetAppPortOrLog(routing.Port(o.port))
	}

	dialer := appnetDialer{appCl: appCl, marketPort: routing.Port(o.marketPort)}

	// The gate takes over uiAddr and moves the engine to a private port. Failure is fatal, since
	// a caller who passed --password-file must never be served ungated.
	if err := loadUIPassword(o.passwordFile); err != nil {
		err = fmt.Errorf("password file %s: %w", o.passwordFile, err)
		appCl.SetErrorOrLog(err)
		return err
	}
	if o.passwordFile != "" && !uiPasswordSet() {
		err := fmt.Errorf(
			"password file %s holds no usable credential; refusing to serve the trading UI ungated",
			o.passwordFile,
		)
		appCl.SetErrorOrLog(err)
		return err
	}
	engineAddr, err := gatedServer(ctx, o.uiAddr, appCl.Log())
	if err != nil {
		err = fmt.Errorf("serve trading UI gate: %w", err)
		appCl.SetErrorOrLog(err)
		return err
	}

	// The client holds no connection while idle, so the visor cannot tell that it
	// runs, and its own late "Starting" write can otherwise stay.
	appCl.SetStatusOrLog(appserver.AppDetailedStatusRunning)
	statusDone := make(chan struct{})
	go func() {
		defer close(statusDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				appCl.SetStatusOrLog(appserver.AppDetailedStatusRunning)
			}
		}
	}()

	cfg := skydexclient.Config{UIAddr: engineAddr, DefaultPK: o.marketPK}
	errCh := make(chan error, 1)
	go func() { errCh <- skydexclient.Run(ctx, cfg, dialer, logrusbridge.New(appCl.Log())) }()

	termCh := make(chan os.Signal, 1)
	signal.Notify(termCh, os.Interrupt)
	defer signal.Stop(termCh)

	select {
	case <-termCh:
		appCl.LogInfo("Received interrupt signal, shutting down gracefully...")
	case err := <-errCh:
		if err != nil {
			appCl.LogError("skydex-client engine stopped: %v", err)
		}
		// Test ctx.Err(), not err, since the engine returns nil even when its UI port bind fails.
		// The body stays generic because engine errors can carry local paths.
		if ctx.Err() == nil {
			appCl.NotifyOrLog("SkyDEX", "Trading client stopped unexpectedly", notifyTagLifecycle)
			cancel()
			<-statusDone
			err = engineStopError(err)
			appCl.SetErrorOrLog(err)
			return err
		}
	case <-ctx.Done():
		appCl.LogInfo("Context canceled, shutting down...")
	}
	cancel()
	<-statusDone
	appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)

	return nil
}
