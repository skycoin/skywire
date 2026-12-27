// Package skysocksc cmd/skywire-cli/commands/proxy/testrun.go c4-vis-cli
package skysocksc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/net/proxy"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cmdutil"
	services "github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// proxyTestFirstPort is the listening port of the first proxy-test client.
const proxyTestFirstPort = 10800

// proxyTestStartWait bounds the route setup of one tested proxy.
const proxyTestStartWait = 30 * time.Second

// proxyCandidate is a proxy server that is to be tested.
type proxyCandidate struct {
	pk       cipher.PubKey
	country  string
	version  string
	direct   bool
	viaVisor string
}

// proxyTestApp is a local client that the tests use in turn.
type proxyTestApp struct {
	name string
	addr string
}

// proxyDialed reports whether the client has reached its server. The status
// Running alone comes before the server is dialed.
func proxyDialed(state *appserver.AppState) bool {
	return state.Status == appserver.AppStatusRunning && state.DetailedStatus != appserver.AppDetailedStatusStarting
}

// proxyTestPause is the time between two tests, with 0 as the automatic value.
func proxyTestPause(delay, batch int) time.Duration {
	if delay <= 0 && batch > 1 {
		return 500 * time.Millisecond
	}
	return time.Duration(max(delay, 0)) * time.Millisecond
}

// listenHostPort completes a bare ":port" listening address.
func listenHostPort(listen string) string {
	if strings.HasPrefix(listen, ":") {
		return "127.0.0.1" + listen
	}
	return listen
}

func proxyTestRun(cmd *cobra.Command) {
	// The keys are checked before anything on the visor is changed.
	internal.CheckDirectViaScheme(cmd.Flags(), viaVisor, "a visor public key to route a 2-hop test through")
	var viaPK, onlyPK cipher.PubKey
	if viaVisor != "" {
		if err := viaPK.Set(viaVisor); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid via visor public key: %w", err))
		}
	}
	if pk != "" {
		if err := onlyPK.Set(pk); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid public key: %w", err))
		}
	}
	if testBatchSize < 1 {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--batch must be at least 1"))
	}

	// Progress must not mix with machine output.
	progress := cmdutil.Stdout()
	if cliout.MachineMode(cmd) {
		progress = cmdutil.Stderr()
	}
	say := func(format string, args ...any) { fmt.Fprintf(progress, format, args...) } //nolint:errcheck,gosec

	link, err := clirpc.ReconnectorOpen(cmd.Flags())
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
	}
	session := newProxyTestSession(cmd, link)
	defer session.end()

	// A test through a chosen visor needs routes over its present transports.
	if err := session.limitRoutes(existingTpOnly || viaVisor != "", forceLocalRoutes || viaVisor != ""); err != nil {
		session.fatal(err)
	}

	candidates := proxyCandidates(cmd, session, onlyPK, viaPK, say)
	if len(candidates) == 0 {
		internal.PrintOutput(cmd.Flags(), []ProxyTestResult{}, "No proxies to test (with current filters)\n")
		return
	}
	if viaVisor != "" {
		say("Testing %d destinations via %s (batch=%d, timeout=%ds)\n", len(candidates), viaVisor, testBatchSize, testTimeout)
	} else {
		say("Processing %d proxies (batch=%d, timeout=%ds)...\n", len(candidates), testBatchSize, testTimeout)
	}

	results, aborted := proxyTestAll(session, candidates, proxyTestApps(session, min(testBatchSize, len(candidates)), say), say)
	session.end()

	failed := 0
	for _, r := range results {
		if !r.Success {
			failed++
		}
	}
	summary := "proxies working"
	if testConnectOnly {
		summary = "proxies connected"
	}
	internal.PrintOutput(cmd.Flags(), results, fmt.Sprintf("%s\nSummary: %d/%d %s\n", proxyTestTable(results), len(results)-failed, len(results), summary))
	if aborted || (pk != "" && failed > 0) {
		cmdutil.Exit(1)
	}
}

// proxyCandidates chooses the servers: the one of --pk, the neighbors of the
// visor of --via, or those of the service discovery.
func proxyCandidates(cmd *cobra.Command, session *proxyTestSession, onlyPK, viaPK cipher.PubKey, say func(string, ...any)) []proxyCandidate {
	var transports []*visorapi.TransportSummary
	err := session.call(func(c visorapi.API) (err error) {
		transports, err = c.Transports(nil, nil, false)
		return err
	})
	if err != nil {
		session.fatal(fmt.Errorf("failed to get transports: %w", err))
	}
	connected := make(map[cipher.PubKey]bool)
	for _, tp := range transports {
		connected[tp.Remote] = true
	}

	if !onlyPK.Null() {
		direct := connected[onlyPK]
		if viaVisor != "" {
			direct = connected[viaPK]
		}
		return []proxyCandidate{{pk: onlyPK, direct: direct, viaVisor: viaVisor}}
	}

	var candidates []proxyCandidate
	if viaVisor != "" {
		err := session.call(func(c visorapi.API) error {
			entries, err := c.DiscoverTransportsByPK(viaPK)
			if err != nil {
				return err
			}
			seen := map[cipher.PubKey]bool{viaPK: true}
			candidates = nil
			for _, entry := range entries {
				for _, edge := range entry.Edges {
					if seen[edge] {
						continue
					}
					seen[edge] = true
					candidates = append(candidates, proxyCandidate{pk: edge, direct: connected[viaPK], viaVisor: viaVisor})
				}
			}
			return nil
		})
		if err != nil {
			session.fatal(fmt.Errorf("failed to query transports for via visor: %w", err))
		}
		if len(candidates) == 0 {
			session.fatal(fmt.Errorf("the via visor %s has no transports", viaVisor))
		}
		return candidates
	}

	sdFullURL := sdURL + "/api/services?type=" + serviceType
	sds, err := clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDirSD, sdFullURL), sdFullURL, cacheFilesAge)
	if err != nil {
		session.fatal(err)
	}
	var servers []services.Service
	if err := json.Unmarshal([]byte(sds), &servers); err != nil {
		session.fatal(fmt.Errorf("failed to parse service discovery response: %w", err))
	}
	withTransport := 0
	for _, svc := range servers {
		if country != "" && (svc.Geo == nil || !strings.EqualFold(svc.Geo.Country, country)) {
			continue
		}
		if !strings.HasPrefix(svc.Version, testVersion) {
			continue
		}
		server := svc.Addr.PubKey()
		direct := connected[server]
		if testConnectOnly && direct {
			continue // nothing left to do
		}
		if !testConnectOnly && testOnlyWithTp && !direct {
			continue
		}
		if direct {
			withTransport++
		}
		candidate := proxyCandidate{pk: server, version: svc.Version, direct: direct}
		if svc.Geo != nil {
			candidate.country = svc.Geo.Country
		}
		candidates = append(candidates, candidate)
	}
	if testVerbose {
		say("Found %d proxy servers, %d match (%d with existing transport)\n", len(servers), len(candidates), withTransport)
	}
	return candidates
}

// proxyTestApps prepares the clients: the user's own for one test at a time,
// new ones for several at once, and none for --connect.
func proxyTestApps(session *proxyTestSession, count int, say func(string, ...any)) []proxyTestApp {
	if testConnectOnly {
		return make([]proxyTestApp, count)
	}
	if testBatchSize == 1 {
		if err := session.borrowApp(defaultClientName); err != nil {
			session.fatal(err)
		}
		return []proxyTestApp{{name: defaultClientName, addr: addr}}
	}
	say("Setting up %d test clients...\n", count)
	binary := defaultClientName
	if useExternal {
		binary = "skywire"
	}
	var apps []proxyTestApp
	for i := range count {
		app := proxyTestApp{name: fmt.Sprintf("proxy-test-%d", i), addr: fmt.Sprintf(":%d", proxyTestFirstPort+i)}
		if err := session.addTestApp(app.name, binary); err != nil {
			say("Warning: failed to add test client %s: %v\n", app.name, err)
			continue
		}
		apps = append(apps, app)
	}
	if len(apps) == 0 {
		session.fatal(fmt.Errorf("failed to create any test clients"))
	}
	return apps
}

// proxyTestAll tests the candidates, as many at once as there are clients.
func proxyTestAll(session *proxyTestSession, candidates []proxyCandidate, apps []proxyTestApp, say func(string, ...any)) (results []ProxyTestResult, aborted bool) {
	results = make([]ProxyTestResult, len(candidates))
	for i, c := range candidates {
		results[i] = ProxyTestResult{
			PublicKey: c.pk.String(), Country: c.country, Version: c.version,
			Direct: c.direct, ViaVisor: c.viaVisor, Error: "not tested",
		}
	}
	free := make(chan proxyTestApp, len(apps))
	for _, app := range apps {
		free <- app
	}

	var wg sync.WaitGroup
	var completed atomic.Int32
	var lost atomic.Bool
	var printing sync.Mutex
	pause := proxyTestPause(testDelay, testBatchSize)
	for i, candidate := range candidates {
		if i > 0 {
			time.Sleep(pause)
		}
		app := <-free
		if lost.Load() {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { free <- app }()
			result := &results[i]
			err := proxyTestOne(session, app, candidate.pk, result)
			result.Error = ""
			if err != nil {
				result.Error = err.Error()
				if errors.Is(err, clirpc.ErrVisorGone) || errors.Is(err, errTestEnded) {
					lost.Store(true)
				}
			}
			printing.Lock()
			defer printing.Unlock()
			current := int(completed.Add(1))
			if testVerbose || testBatchSize <= 5 || current%10 == 0 || current == len(candidates) {
				say("[%d/%d] %s\n", current, len(candidates), proxyTestLine(*result))
			}
		}()
	}
	wg.Wait()
	if lost.Load() {
		say("\nTest aborted, showing partial results (%d completed)...\n", completed.Load())
	}
	return results, lost.Load()
}

func proxyTestOne(session *proxyTestSession, app proxyTestApp, server cipher.PubKey, result *ProxyTestResult) error {
	if testConnectOnly {
		start := time.Now()
		err := session.call(func(c visorapi.API) error {
			timeout := time.Duration(testTimeout) * time.Second
			_, err := c.AddTransport(server, "stcpr", timeout, "", false, false)
			if err != nil && !clirpc.ConnectionLost(err) {
				_, err = c.AddTransport(server, "sudph", timeout, "", false, false)
			}
			return err
		})
		if err != nil {
			return err
		}
		result.Success, result.Connected = true, true
		result.Latency = float64(time.Since(start).Milliseconds())
		return nil
	}

	metrics := proxyTestRequest(session, app, server)
	if metrics.err != nil {
		return metrics.err
	}
	result.Success = true
	result.Latency = metrics.latencyMs
	result.Bandwidth = metrics.bandwidthKbps
	result.ProxyIP = metrics.proxyIP
	result.ProxyCountry = metrics.proxyCountry
	result.ProxyCity = metrics.proxyCity
	result.Response = metrics.response
	return nil
}

// proxyTestStart points the client at server and waits until it is connected.
func proxyTestStart(session *proxyTestSession, app proxyTestApp, server cipher.PubKey) error {
	err := session.call(func(c visorapi.API) error {
		if err := c.StopApp(app.name); clirpc.ConnectionLost(err) {
			return err
		}
		return nil // it was not running
	})
	if err != nil {
		return err
	}
	time.Sleep(100 * time.Millisecond)

	err = session.call(func(c visorapi.API) error {
		return c.DoCustomSetting(app.name, map[string]any{"app": defaultClientName, "--srv": server.String(), "--addr": app.addr})
	})
	if err != nil {
		return fmt.Errorf("configure failed: %w", err)
	}
	if err := session.call(func(c visorapi.API) error { return c.StartApp(app.name) }); err != nil {
		return fmt.Errorf("start failed: %w", err)
	}

	last := ""
	started := time.Now()
	for time.Since(started) < proxyTestStartWait {
		var state *appserver.AppState
		err := session.call(func(c visorapi.API) (err error) {
			state, err = c.App(app.name)
			return err
		})
		if errors.Is(err, clirpc.ErrVisorGone) || errors.Is(err, errTestEnded) {
			return err
		}
		if err == nil {
			last = state.DetailedStatus
			// Stopped can be the state from before the start.
			stopped := state.Status == appserver.AppStatusStopped && time.Since(started) > 2*time.Second
			switch {
			case proxyDialed(state):
				return nil
			case state.Status == appserver.AppStatusErrored || stopped:
				if last == "" {
					last = "the client ended without an error message"
				}
				return errors.New(last)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if last == "" {
		last = "no status"
	}
	return fmt.Errorf("startup timeout (%s)", last)
}

func proxyTestRequest(session *proxyTestSession, app proxyTestApp, server cipher.PubKey) (result proxyTestMetrics) {
	if result.err = proxyTestStart(session, app, server); result.err != nil {
		return result
	}
	// Small delay for connection
	time.Sleep(300 * time.Millisecond)

	dialer, err := proxy.SOCKS5("tcp", listenHostPort(app.addr), nil, internal.LoopbackDialer)
	if err != nil {
		result.err = fmt.Errorf("SOCKS5: %w", err)
		return result
	}
	transport := &http.Transport{
		DialContext: func(_ context.Context, network, addr string) (net.Conn, error) {
			return dialer.Dial(network, addr)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Duration(testTimeout) * time.Second}

	start := time.Now()
	resp, err := client.Get(testURL)
	if err != nil {
		result.err = fmt.Errorf("request failed: %w", err)
		return result
	}
	defer resp.Body.Close() //nolint:errcheck,gosec
	result.latencyMs = float64(time.Since(start).Milliseconds())

	bodyStart := time.Now()
	body := readAllWithLimit(resp.Body, 64*1024)
	if took := time.Since(bodyStart); took.Milliseconds() > 0 {
		result.bandwidthKbps = (float64(len(body)) * 8 / 1000) / took.Seconds()
	}
	result.response = strings.TrimSpace(string(body))
	result.proxyIP, result.proxyCountry, result.proxyCity = extractGeoInfo(result.response)
	if resp.StatusCode != http.StatusOK {
		result.err = fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return result
}

// proxyTestLocation is "city,country", or what is known of it.
func proxyTestLocation(r ProxyTestResult) string {
	if r.ProxyCountry != "" && r.ProxyCity != "" {
		return r.ProxyCity + "," + r.ProxyCountry
	}
	return r.ProxyCountry
}

// proxyTestLine is the progress line of one result.
func proxyTestLine(r ProxyTestResult) string {
	server := r.PublicKey
	if r.Version != "" {
		server += " [" + r.Version + "]"
	}
	if !r.Success {
		return fmt.Sprintf("FAIL %s - %s", server, r.Error)
	}
	line := fmt.Sprintf("OK %s - %.0fms", server, r.Latency)
	for _, part := range []string{proxyTestLocation(r), r.ProxyIP} {
		if part != "" {
			line += " " + part
		}
	}
	if r.Bandwidth > 0 {
		line += fmt.Sprintf(" %.1fkbps", r.Bandwidth)
	}
	return line
}

func proxyTestTable(results []ProxyTestResult) string {
	orDash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	row := func(cells ...string) { _, _ = io.WriteString(w, strings.Join(cells, "\t")+"\n") } //nolint:errcheck
	switch {
	case testConnectOnly:
		row("PUBLIC KEY", "COUNTRY", "VERSION", "STATUS", "TIME")
	case viaVisor != "":
		row("PUBLIC KEY", "VIA", "STATUS", "LATENCY", "BW", "LOCATION", "PROXY IP")
	default:
		row("PUBLIC KEY", "COUNTRY", "STATUS", "LATENCY", "BW", "LOCATION", "PROXY IP")
	}
	for _, r := range results {
		status, latency, bandwidth := "fail", "-", "-"
		if r.Success {
			status, latency = "ok", fmt.Sprintf("%.0fms", r.Latency)
			if r.Bandwidth > 0 {
				bandwidth = fmt.Sprintf("%.0fkbps", r.Bandwidth)
			}
		}
		switch {
		case testConnectOnly:
			row(r.PublicKey, r.Country, r.Version, status, latency)
		case viaVisor != "":
			row(r.PublicKey, orDash(r.ViaVisor), status, latency, bandwidth, orDash(proxyTestLocation(r)), orDash(r.ProxyIP))
		default:
			row(r.PublicKey, r.Country, status, latency, bandwidth, orDash(proxyTestLocation(r)), orDash(r.ProxyIP))
		}
	}
	_ = w.Flush() //nolint:errcheck
	return b.String()
}
