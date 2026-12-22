// Package clidmsg cmd/skywire-cli/commands/dmsg/curl.go c4-vis-cli
package clidmsg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/spf13/cobra"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	curlData         string
	curlOutput       string
	curlAgent        string
	curlTries        int
	curlWait         int
	curlReplace      bool
	curlVerbose      bool
	curlVerboseLevel string
	curlWT           bool
	curlDisc         string
)

func init() {
	curlCmd.Flags().SortFlags = false
	curlCmd.Flags().StringVarP(&rpcAddr, "rpc", "", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	curlCmd.Flags().StringVarP(&logLvl, "loglvl", "l", "fatal", "[ debug | warn | error | fatal | panic | trace | info ]")
	curlCmd.Flags().VarP(&sk, "sk", "s", "use a custom secret key (starts new dmsg client instead of using visor's)")
	curlCmd.Flags().StringVarP(&curlData, "data", "d", "", "HTTP POST data")
	curlCmd.Flags().StringVarP(&curlOutput, "out", "o", "", "output filepath")
	curlCmd.Flags().BoolVarP(&curlReplace, "replace", "r", false, "replace existing output file")
	curlCmd.Flags().IntVarP(&curlTries, "try", "t", 1, "download attempts (0 unlimits)")
	curlCmd.Flags().IntVarP(&curlWait, "wait", "w", 0, "time to wait between attempts (seconds)")
	curlCmd.Flags().StringVarP(&curlAgent, "agent", "a", "skywire-cli/"+buildinfo.Version(), "HTTP user agent")
	curlCmd.Flags().BoolVarP(&curlVerbose, "verbose", "v", false, "stream visor's dmsg-layer logs to stderr while the request is in flight")
	curlCmd.Flags().StringVar(&curlVerboseLevel, "verbose-level", "debug", "minimum log level when --verbose is set: trace|debug|info|warn|error")
	curlCmd.Flags().BoolVar(&curlWT, "wt", false, "standalone (--sk): dial the dmsg-server session over WebTransport (HTTP/3) with no TCP/QUIC fallback")
	curlCmd.Flags().StringVar(&curlDisc, "disc", "", "standalone (--wt): HTTP dmsg-discovery URL to fetch the WebTransport server set from (e.g. http://dmsg-discovery:9090)")
	curlCmd.Flags().StringVar(&attachSocket, "attach", "", "standalone (--sk): attach to a local visor's dmsg relay `socket` instead of dialing dmsg servers")
	if os.Getenv("DMSG_SK") != "" {
		sk.Set(os.Getenv("DMSG_SK")) //nolint
	}
}

var curlCmd = &cobra.Command{
	Use:   "curl <dmsg-url>",
	Short: "Fetch data over dmsg",
	Long: `DMSG curl - fetch data over dmsg network.

By default uses the local visor's dmsg client via RPC.
Use --sk flag to start a standalone dmsg client instead.

Example URLs:
  dmsg://<public-key>:<port>/path
  dmsg://<public-key>/path  (port defaults to 80)`,
	Args:                  cobra.ExactArgs(1),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		log := logging.MustGetLogger("dmsg-curl")
		if logLvl != "" {
			if lvl, err := logging.LevelFromString(logLvl); err == nil {
				logging.SetLevel(lvl)
				// --loglvl=debug|trace implies --verbose unless the
				// user explicitly opted out. Mirrors the standalone
				// 'skywire dmsg curl' which prints dmsg-layer chatter
				// at debug level natively — when the request is
				// proxied through the visor, we want the same
				// experience by default.
				if !cmd.Flags().Changed("verbose") && lvl >= logging.DebugLevel {
					curlVerbose = true
				}
			}
		}

		// Parse URL
		parsedURL, err := url.Parse(args[0])
		if err != nil {
			return fmt.Errorf("failed to parse URL: %w", err)
		}

		// Validate URL scheme
		if parsedURL.Scheme != "dmsg" {
			return fmt.Errorf("invalid URL scheme: expected 'dmsg', got '%s'", parsedURL.Scheme)
		}

		// Extract destination from URL host
		destSlc := strings.Split(parsedURL.Host, ":")
		if len(destSlc) == 1 {
			destSlc = append(destSlc, "80")
		}
		var destPK cipher.PubKey
		if err := destPK.Set(destSlc[0]); err != nil {
			return fmt.Errorf("invalid public key in URL: %w", err)
		}

		ctx, cancel := cmdutil.SignalContext(context.Background(), log)
		defer cancel()

		// Check if we're using standalone mode (--sk flag provided) or visor mode
		pk, skErr := sk.PubKey()
		if skErr != nil {
			// --wt forces the standalone WebTransport path, which bootstraps
			// its own dmsg client — it needs a client identity, so require --sk
			// rather than silently falling back to the visor's TCP dmsg client.
			if curlWT {
				return fmt.Errorf("dmsg curl --wt requires a standalone client identity: pass --sk <hex> (the visor's dmsg client does not use the WebTransport carrier)")
			}
			// No valid SK provided, use visor's dmsg client via RPC
			return curlViaVisor(cmd, ctx, log, args[0])
		}

		// Standalone mode - start new dmsg client with provided SK
		log.Info("Starting standalone dmsg client")
		return curlStandalone(ctx, log, pk, sk, parsedURL)
	},
}

// curlViaVisor performs the curl request using the visor's dmsg client via RPC.
//
// net/rpc.Call is synchronous and ignores context, so a slow visor-side
// dial — which is exactly what happens when the target DMSG peer is
// unreachable, the visor sits in DialStream until its 15s server-side
// HTTP timeout — would leave the CLI unresponsive to ctrl+c. We
// dispatch the RPC in a goroutine and select against ctx.Done() so
// SIGINT / per-attempt timeout cancels the wait promptly. The RPC
// itself still runs to completion on the visor (we can't actually
// abort net/rpc); ctrl+c just lets the CLI exit cleanly while the
// visor side cleans itself up via its own timeout.
func curlViaVisor(cmd *cobra.Command, ctx context.Context, log *logging.Logger, dmsgURL string) error {
	rpcClient, err := rpcClient(cmd)
	if err != nil {
		return fmt.Errorf("RPC connection failed; is skywire running?: %w", err)
	}
	defer rpcClient.Close() //nolint:errcheck

	// --verbose: open a gRPC log stream filtered to dmsg-layer modules
	// BEFORE the request fires so we capture the full DialStream lifecycle
	// (lookup → server delegate → handshake → http roundtrip). The
	// helper handles the subscribe-handshake race. Canceling ctx (SIGINT)
	// tears the stream down.
	var verboseStream *clirpc.VerboseStream
	if curlVerbose {
		vs, vErr := clirpc.OpenVerbose(ctx, clirpc.AddrOr(rpcAddr), clirpc.VerboseFilter{
			Modules: []string{"dmsgC", "dmsghttp", "dmsg_grpc", "dmsg_disc", "dmsg_tracker"},
			Level:   curlVerboseLevel,
		})
		if vErr != nil {
			return vErr
		}
		verboseStream = vs
		if err := vs.WaitSubscribed(ctx, 2*time.Second); err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
	}
	defer func() {
		if verboseStream != nil {
			verboseStream.Close()
		}
	}()

	// Prepare output
	output := cmdutil.Stdout()
	if curlOutput != "" {
		f, err := prepareOutputFile(curlOutput, curlReplace)
		if err != nil {
			return fmt.Errorf("failed to prepare output file: %w", err)
		}
		defer f.Close() //nolint:errcheck
		output = f
	}

	// Prepare request
	req := visorapi.DmsgHTTPRequest{
		URL:    dmsgURL,
		Method: http.MethodGet,
		Header: map[string]string{
			"User-Agent": curlAgent,
		},
	}
	if curlData != "" {
		req.Method = http.MethodPost
		req.Body = []byte(curlData)
		req.Header["Content-Type"] = "text/plain"
	}

	// Make request via visor
	tries := curlTries
	if tries == 0 {
		tries = 1<<31 - 1 // Effectively unlimited
	}

	var lastErr error
	for i := 0; i < tries; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(curlWait) * time.Second):
			}
			log.Debugf("Attempt %d/%d...", i+1, curlTries)
		}

		// Run the RPC in a goroutine so SIGINT / ctx cancellation
		// can interrupt the wait. The visor's server-side handler
		// has its own 15s HTTP timeout, so it returns regardless.
		type result struct {
			resp *visorapi.DmsgHTTPResponse
			err  error
		}
		done := make(chan result, 1)
		go func() {
			resp, err := rpcClient.DmsgHTTP(req)
			done <- result{resp, err}
		}()

		var resp *visorapi.DmsgHTTPResponse
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-done:
			resp, err = r.resp, r.err
		}
		if err != nil {
			lastErr = err
			log.WithError(err).Debug("Request failed")
			continue
		}

		// Write response
		if resp.StatusCode >= 400 {
			log.Warnf("HTTP %d: %s", resp.StatusCode, resp.Status)
		}

		_, err = output.Write(resp.Body)
		if err != nil {
			return fmt.Errorf("failed to write output: %w", err)
		}

		if curlOutput != "" {
			cmdutil.Printf("Downloaded %d bytes to %s\n", len(resp.Body), curlOutput)
		}
		return nil
	}

	return fmt.Errorf("all attempts failed: %w", lastErr)
}

// curlStandalone performs the curl request using a standalone dmsg client
func curlStandalone(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, parsedURL *url.URL) error {
	// Start dmsg client. --wt forces a WebTransport-only client (its
	// server session rides dmsg-over-WebTransport with no TCP fallback);
	// otherwise the default embedded-server bootstrap is used.
	var (
		dmsgC     *dmsg.Client
		closeDmsg func()
		err       error
	)
	if curlWT {
		dmsgC, closeDmsg, err = startDmsgClientWT(ctx, log, pk, sk, curlDisc)
	} else {
		dmsgC, closeDmsg, err = startDmsgClient(ctx, log, pk, sk)
	}
	if err != nil {
		return fmt.Errorf("failed to start dmsg client: %w", err)
	}
	defer closeDmsg()

	// Create HTTP client with dmsg transport
	httpClient := &http.Client{
		Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgC),
	}

	// Prepare output
	output := cmdutil.Stdout()
	if curlOutput != "" {
		f, err := prepareOutputFile(curlOutput, curlReplace)
		if err != nil {
			return fmt.Errorf("failed to prepare output file: %w", err)
		}
		defer f.Close() //nolint:errcheck
		output = f
	}

	// Make request
	tries := curlTries
	if tries == 0 {
		tries = 1<<31 - 1 // Effectively unlimited
	}

	var lastErr error
	for i := 0; i < tries; i++ {
		if i > 0 {
			log.Debugf("Attempt %d/%d...", i+1, curlTries)
			time.Sleep(time.Duration(curlWait) * time.Second)
		}

		var req *http.Request
		var err error
		if curlData != "" {
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, parsedURL.String(), strings.NewReader(curlData))
			if err == nil {
				req.Header.Set("Content-Type", "text/plain")
			}
		} else {
			req, err = http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
		}
		if err != nil {
			return fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("User-Agent", curlAgent)

		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = err
			log.WithError(err).Debug("Request failed")
			if isFatalHTTPErr(err) {
				return fmt.Errorf("fatal error: %w", err)
			}
			continue
		}
		defer resp.Body.Close() //nolint:errcheck

		// Write response
		if resp.StatusCode >= 400 {
			log.Warnf("HTTP %d: %s", resp.StatusCode, resp.Status)
		}

		n, err := io.Copy(output, resp.Body)
		if err != nil {
			lastErr = err
			log.WithError(err).Debug("Failed to read response")
			continue
		}

		if curlOutput != "" {
			cmdutil.Printf("Downloaded %d bytes to %s\n", n, curlOutput)
		}
		return nil
	}

	return fmt.Errorf("all attempts failed: %w", lastErr)
}

// startDmsgClient starts a standalone dmsg client
func startDmsgClient(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey) (*dmsg.Client, func(), error) {
	// --attach: ride the local visor's relay instead of dialing servers. It
	// comes first because it is mutually exclusive with everything below —
	// an attached client has no server session and no discovery entry, and
	// seeding it with the embedded prod server set would only give the serve
	// loop somewhere else to go if the socket were briefly unavailable, which
	// is precisely the fallback an operator chooses --attach to prevent.
	if attachSocket != "" {
		network, addr := dmsgclient.AttachTarget(attachSocket)
		c, stop, _, err := dmsgclient.StartDmsgLocalRelay(ctx, log, pk, sk, network, addr)
		return c, stop, err
	}

	// Use DMSG servers from deployment config (respects SKYDEPLOY env override).
	if len(dmsg.Prod.DmsgServers) == 0 {
		return nil, nil, fmt.Errorf("no DMSG servers configured")
	}

	// Bootstrap with the embedded prod server set + dmsg-only Entry()
	// fallback. No plain-HTTP egress to dmsg-discovery occurs.
	bootstrap, err := dmsgboot.BootstrapDmsg(ctx, log, pk, sk, dmsg.Prod.DmsgServers,
		"", deployment.Prod.DmsgDiscoveryDmsg, "")
	if err != nil {
		return nil, nil, fmt.Errorf("dmsg bootstrap: %w", err)
	}
	dmsgC := bootstrap.Client
	closer := bootstrap.Close

	// Wait for ready
	select {
	case <-ctx.Done():
		closer()
		return nil, nil, ctx.Err()
	case <-dmsgC.Ready():
		log.Debug("DMSG client ready")
	case <-time.After(30 * time.Second):
		closer()
		return nil, nil, fmt.Errorf("timeout waiting for dmsg client")
	}

	stop := func() {
		_ = dmsgC.Close() //nolint:errcheck
	}

	return dmsgC, stop, nil
}

// startDmsgClientWT starts a standalone dmsg client whose server session is
// dialed over WebTransport (HTTP/3-over-QUIC) with NO TCP/QUIC fallback.
//
// Unlike startDmsgClient it does NOT seed from the embedded server set: the
// WebTransport endpoint (Server.AddressWT) and its pinned self-signed cert
// hash (Server.CertHashWT) live only in the discovery-PUBLISHED entry, not in
// the address-only embedded seed. So the server set is fetched from the HTTP
// dmsg-discovery (discURL) — those entries carry AddressWT + CertHashWT — and
// WithCarriers(WT)+WithStrictCarrier make the session dial WebTransport and
// forbid a silent fall-back to TCP/QUIC. A successful fetch through this
// client therefore proves the traffic actually rode dmsg-over-WebTransport.
func startDmsgClientWT(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, discURL string) (*dmsg.Client, func(), error) {
	if discURL == "" {
		discURL = deployment.Prod.DmsgDiscovery
	}
	if discURL == "" {
		return nil, nil, fmt.Errorf("no dmsg-discovery URL for --wt; pass --disc http://<host>:<port>")
	}

	// embeddedServers=nil + a plain-HTTP discovery URL makes BootstrapDmsg
	// fetch the full server entries (incl. AddressWT/CertHashWT) from
	// discovery, and resolve the request's destination PK over the same HTTP
	// discovery. dmsgDiscoveryDmsg is left empty (we want HTTP discovery, not
	// dmsg-only, since the WT bootstrap has no prior session to read it over).
	bootstrap, err := dmsgboot.BootstrapDmsg(ctx, log, pk, sk, nil, discURL, "", "",
		dmsgboot.WithCarriers(dmsg.CarrierWT), dmsgboot.WithStrictCarrier())
	if err != nil {
		return nil, nil, fmt.Errorf("dmsg bootstrap (wt): %w", err)
	}
	dmsgC := bootstrap.Client
	closer := bootstrap.Close

	select {
	case <-ctx.Done():
		closer()
		return nil, nil, ctx.Err()
	case <-dmsgC.Ready():
		log.Debug("DMSG client ready (WebTransport carrier)")
	case <-time.After(30 * time.Second):
		closer()
		return nil, nil, fmt.Errorf("timeout waiting for dmsg client (wt)")
	}

	return dmsgC, closer, nil
}

func rpcClient(_ *cobra.Command) (visorapi.API, error) {
	const rpcDialTimeout = time.Second * 5
	conn, err := vnet.DialTimeout("tcp", clirpc.AddrOr(rpcAddr), rpcDialTimeout)
	if err != nil {
		return nil, err
	}
	log := logging.MustGetLogger("rpc")
	return visorapi.NewRPCClient(log, conn, visorapi.RPCPrefix, 0), nil
}

func prepareOutputFile(path string, replace bool) (*os.File, error) {
	_, err := os.Stat(path)
	if err == nil {
		// File exists
		if !replace {
			return nil, fmt.Errorf("file already exists: %s (use -r to replace)", path)
		}
		return os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0644) //nolint:gosec
	}
	if errors.Is(err, fs.ErrNotExist) {
		return os.Create(path) //nolint:gosec
	}
	return nil, err
}

func isFatalHTTPErr(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}
