// Package clidmsg cmd/skywire-cli/commands/dmsg/curl.go c4-vis-cli
package clidmsg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/spf13/cobra"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/util/pathutil"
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
	curlCmd.Flags().StringVar(&curlDisc, "disc", "", "standalone (--wt): dmsg-discovery URL to fetch the WebTransport server set from, dmsg:// or http:// (default: the deployment's)")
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

	if curlOutput != "" {
		if err := curlOutputCheck(curlOutput, curlReplace); err != nil {
			return fmt.Errorf("failed to prepare output file: %w", err)
		}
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

		if resp.StatusCode >= 400 {
			return curlStatusError(resp.StatusCode, bytes.NewReader(resp.Body))
		}
		if curlOutput == "" {
			if _, err := cmdutil.Stdout().Write(resp.Body); err != nil {
				return fmt.Errorf("failed to write output: %w", err)
			}
			return nil
		}
		if err := pathutil.FileReplace(curlOutput, resp.Body, 0o644); err != nil {
			return fmt.Errorf("failed to write output: %w", err)
		}
		cmdutil.Printf("Downloaded %d bytes to %s\n", len(resp.Body), curlOutput)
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
		dmsgC, closeDmsg, err = startDmsgClientWithin(ctx, log, pk, sk, dmsgStartTimeout)
	}
	if err != nil {
		return fmt.Errorf("failed to start dmsg client: %w", err)
	}
	defer closeDmsg()

	// Create HTTP client with dmsg transport
	httpClient := &http.Client{
		Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgC),
	}

	return curlFetch(ctx, log, httpClient, parsedURL.String())
}

// curlFetch does the request over httpClient, up to --try times.
func curlFetch(ctx context.Context, log *logging.Logger, httpClient *http.Client, target string) error {
	if curlOutput != "" {
		if err := curlOutputCheck(curlOutput, curlReplace); err != nil {
			return fmt.Errorf("failed to prepare output file: %w", err)
		}
	}
	tries := curlTries
	if tries == 0 {
		tries = 1<<31 - 1 // Effectively unlimited
	}
	var lastErr error
	for i := 0; i < tries; i++ {
		if i > 0 {
			log.Debugf("Attempt %d/%d...", i+1, curlTries)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(curlWait) * time.Second):
			}
		}
		again, err := curlFetchOnce(ctx, httpClient, target)
		if err == nil || !again {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
		log.WithError(err).Debug("Request failed")
	}
	return fmt.Errorf("all attempts failed: %w", lastErr)
}

// curlFetchOnce does one request. again tells whether another try can help.
func curlFetchOnce(ctx context.Context, httpClient *http.Client, target string) (again bool, err error) {
	method, body := http.MethodGet, io.Reader(nil)
	if curlData != "" {
		method, body = http.MethodPost, strings.NewReader(curlData)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return false, fmt.Errorf("failed to create request: %w", err)
	}
	if curlData != "" {
		req.Header.Set("Content-Type", "text/plain")
	}
	req.Header.Set("User-Agent", curlAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		if isFatalHTTPErr(err) {
			return false, fmt.Errorf("fatal error: %w", err)
		}
		return true, err
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode >= 400 {
		return false, curlStatusError(resp.StatusCode, resp.Body)
	}
	if curlOutput == "" {
		n, err := io.Copy(cmdutil.Stdout(), resp.Body)
		if err != nil {
			// What was printed cannot be taken back, so a second try would follow it.
			return n == 0, fmt.Errorf("response ended after %d bytes: %w", n, err)
		}
		return false, nil
	}
	n, err := curlOutputWrite(curlOutput, resp.Body)
	if err != nil {
		return true, err
	}
	cmdutil.Printf("Downloaded %d bytes to %s\n", n, curlOutput)
	return false, nil
}

// curlStatusError prints the body of an error answer, unless --out is set, and
// returns the status as an error.
func curlStatusError(status int, body io.Reader) error {
	if curlOutput == "" {
		_, _ = io.Copy(cmdutil.Stdout(), body) //nolint:errcheck
	}
	return fmt.Errorf("HTTP %d %s", status, http.StatusText(status))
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

// dmsgStartTimeout limits how long a standalone client may take to connect.
const dmsgStartTimeout = 30 * time.Second

// startDmsgClientWithin is startDmsgClient with a limit on the start alone. The
// client keeps using its context, so that must not carry the deadline itself.
func startDmsgClientWithin(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, timeout time.Duration) (*dmsg.Client, func(), error) {
	return dmsgStartWithin(ctx, timeout, func(ctx context.Context) (*dmsg.Client, func(), error) {
		return startDmsgClient(ctx, log, pk, sk)
	})
}

func dmsgStartWithin(ctx context.Context, timeout time.Duration, start func(context.Context) (*dmsg.Client, func(), error)) (*dmsg.Client, func(), error) {
	clientCtx, cancel := context.WithCancel(ctx)
	limit := time.AfterFunc(timeout, cancel)
	c, stop, err := start(clientCtx)
	if !limit.Stop() && err == nil {
		stop()
		err = context.Canceled
	}
	if err != nil {
		if clientCtx.Err() != nil && ctx.Err() == nil {
			err = fmt.Errorf("no dmsg connection within %s", timeout)
		}
		cancel()
		return nil, nil, err
	}
	return c, func() { stop(); cancel() }, nil
}

// startDmsgClientWT starts a standalone dmsg client whose server session is
// dialed over WebTransport only. The discovery entries carry the WebTransport
// address and certificate hash, the embedded servers do not.
func startDmsgClientWT(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, discURL string) (*dmsg.Client, func(), error) {
	if discURL == "" {
		discURL = deployment.Prod.DmsgDiscovery
	}
	if discURL == "" {
		return nil, nil, fmt.Errorf("no dmsg-discovery URL for --wt; pass --disc http://<host>:<port>")
	}
	httpDisc, dmsgDisc := discURL, ""
	var servers []disc.Entry
	if strings.HasPrefix(discURL, "dmsg://") {
		// Only a dmsg client can read this discovery, so ask with a normal one first.
		var err error
		if servers, err = dmsgServersOverDmsg(ctx, log, discURL); err != nil {
			return nil, nil, fmt.Errorf("read the servers from %s: %w", discURL, err)
		}
		httpDisc, dmsgDisc = "", discURL
	}
	return dmsgStartWithin(ctx, dmsgStartTimeout, func(ctx context.Context) (*dmsg.Client, func(), error) {
		bootstrap, err := dmsgboot.BootstrapDmsg(ctx, log, pk, sk, servers, httpDisc, dmsgDisc, "",
			dmsgboot.WithCarriers(dmsg.CarrierWT), dmsgboot.WithStrictCarrier())
		if err != nil {
			return nil, nil, fmt.Errorf("dmsg bootstrap (wt): %w", err)
		}
		select {
		case <-ctx.Done():
			bootstrap.Close()
			return nil, nil, ctx.Err()
		case <-bootstrap.Client.Ready():
			log.Debug("DMSG client ready (WebTransport carrier)")
		}
		return bootstrap.Client, bootstrap.Close, nil
	})
}

// dmsgServersOverDmsg lists the servers that offer WebTransport, read from a
// dmsg:// discovery with a client of its own.
func dmsgServersOverDmsg(ctx context.Context, log *logging.Logger, discURL string) ([]disc.Entry, error) {
	pk, sk := cipher.GenerateKeyPair()
	c, stop, err := startDmsgClientWithin(ctx, log, pk, sk, dmsgStartTimeout)
	if err != nil {
		return nil, err
	}
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, dmsgStartTimeout)
	defer cancel()
	entries, err := disc.NewHTTP(discURL, &http.Client{Transport: dmsghttp.MakeHTTPTransport(ctx, c)}, log).AllServers(ctx)
	if err != nil {
		return nil, err
	}
	var servers []disc.Entry
	for _, e := range entries {
		if e != nil && e.Server != nil && e.Server.AddressWT != "" {
			servers = append(servers, *e)
		}
	}
	if len(servers) == 0 {
		return nil, errors.New("no server offers WebTransport")
	}
	return servers, nil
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

// curlOutputCheck refuses an existing file without --replace. It opens nothing,
// so a request that fails leaves the file as it was.
func curlOutputCheck(path string, replace bool) error {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		_, err = os.Stat(filepath.Dir(path))
		return err
	}
	if err == nil && !replace {
		return fmt.Errorf("file already exists: %s (use -r to replace)", path)
	}
	return err
}

// curlOutputWrite writes body to path once all of it has arrived.
func curlOutputWrite(path string, body io.Reader) (int64, error) {
	old, err := os.Stat(path)
	if err == nil && !old.Mode().IsRegular() {
		return curlOutputCopy(path, body)
	}
	exists := err == nil
	staged, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil && exists {
		staged, err = os.CreateTemp("", "dmsg-curl.*")
	}
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = staged.Close()           //nolint:errcheck
		_ = os.Remove(staged.Name()) //nolint:errcheck
	}()
	n, err := io.Copy(staged, body)
	if err != nil {
		return n, err
	}
	if exists {
		// Written in place, so the file keeps its owner, mode and links.
		if _, err := staged.Seek(0, io.SeekStart); err != nil {
			return n, err
		}
		return curlOutputCopy(path, staged)
	}
	if err := errors.Join(staged.Close(), os.Chmod(staged.Name(), 0o644)); err != nil { //nolint:gosec
		return n, err
	}
	return n, os.Rename(staged.Name(), path)
}

func curlOutputCopy(path string, body io.Reader) (int64, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644) //nolint:gosec
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, body)
	return n, errors.Join(err, f.Close())
}

func isFatalHTTPErr(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}
