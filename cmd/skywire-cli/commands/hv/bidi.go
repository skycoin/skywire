// Package clihv cmd/skywire-cli/commands/hv/bidi.go c4-vis-cli
//
// WebDriver BiDi support so `hv eval` and `hv probe` drive Waterfox and Firefox. Firefox
// allows one session and keeps it after a dropped socket, so prefer `hv drive` (--driver).
package clihv

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/0magnet/wfdrive/bidi"
	"github.com/spf13/cobra"
)

// Protocols a debug port can speak.
const (
	protoCDP  = "cdp"
	protoBiDi = "bidi"
	protoAuto = "auto"
)

// detectProto asks which protocol the debug port speaks. Chromium answers /json/version, and
// Firefox 404s it and answers /session with 400.
func detectProto(port string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	get := func(path string) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+path, nil)
		if err != nil {
			return 0, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()               //nolint:errcheck
		_, _ = io.Copy(io.Discard, resp.Body) //nolint:errcheck // drained only so the connection can be reused
		return resp.StatusCode, nil
	}
	code, err := get("/json/version")
	if err != nil {
		return "", fmt.Errorf("no debug port on %s: %w", port, err)
	}
	if code == http.StatusOK {
		return protoCDP, nil
	}
	if _, err := get("/session"); err != nil {
		return "", fmt.Errorf("port %s answers neither /json/version nor /session: %w", port, err)
	}
	return protoBiDi, nil
}

// resolveProto turns --browser into a protocol, detecting if asked, and reports the choice
// so a wrong one is visible.
func resolveProto(flag, port string) (string, error) {
	switch flag {
	case protoCDP, protoBiDi:
		return flag, nil
	case protoAuto, "":
		p, err := detectProto(port)
		if err != nil {
			return "", err
		}
		cmdutil.Eprintf("port %s speaks %s\n", port, strings.ToUpper(p))
		return p, nil
	}
	return "", fmt.Errorf("--browser must be auto, cdp or bidi, not %q", flag)
}

// sessionWait is how long bidi.NewSession spends waiting out a prior session's
// teardown before giving up (15 tries, 2s apart).
const sessionWait = 30 * time.Second

// Which tab a one-shot BiDi session should work in.
const (
	// tabCurrent attaches to a tab that is already open — what an inspection
	// wants, since a fresh tab holds none of the state being inspected.
	tabCurrent = false
	// tabFresh opens a tab of our own — what watching a load wants, since a
	// reused tab carries whatever ran in it before.
	tabFresh = true
)

// withBiDi runs fn in a one-shot session and releases it on every exit, or the next client
// needs a browser restart. It closes only a tab it opened.
func withBiDi(port string, fresh bool, timeout time.Duration, fn func(*bidi.Driver) error) error {
	// The driver's deadline must outlast the wait for a prior teardown, or the "session held"
	// error is reported as a timeout.
	ctx, cancel := context.WithTimeout(context.Background(), timeout+sessionWait+10*time.Second)
	defer cancel()
	connect := bidi.Attach
	if fresh {
		connect = bidi.Connect
	}
	d, err := connect(ctx, port)
	if err != nil {
		if strings.Contains(err.Error(), "session busy") {
			return fmt.Errorf("%w\nSomething else holds the one session Firefox allows. "+
				"Run `skywire cli hv drive` once and point --driver at it, or quit the client that holds it", err)
		}
		return err
	}
	// End last, so the tab is closed while the session that owns it still
	// exists — deferred calls run in reverse.
	defer d.End()
	if fresh {
		defer func() { _ = d.CloseTab() }() //nolint:errcheck
	} else if err := attachTab(d, bidiTab); err != nil {
		return err
	}

	// A one-shot that is Ctrl-C'd mid-command would otherwise strand the
	// session; the deferred End never runs on a signal.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-sig:
			d.End()
			cmdutil.Exit(130)
		case <-done:
		}
	}()
	return fn(d)
}

// bidiTab is --tab, a URL substring of the open tab to attach to. Empty takes the first, so
// the chosen URL is always printed.
var bidiTab string

// attachTab points the driver at an open tab and says which, since the default first tab may
// be the wrong one.
func attachTab(d *bidi.Driver, want string) error {
	tabURL, err := d.AttachTab(want)
	if err != nil {
		return err
	}
	cmdutil.Eprintf("attached to %s\n", tabURL)
	return nil
}

// driverGet calls one endpoint on a running `hv drive` control port and decodes
// its JSON answer.
func driverGet(addr, path string, q url.Values, timeout time.Duration) (map[string]any, error) {
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	u := strings.TrimSuffix(addr, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("driver at %s: %w", addr, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("driver at %s: %w", addr, err)
	}
	return out, nil
}

// driverString reads one string field out of a driver answer, treating the
// driver's own "ERROR: ..." convention as an error.
func driverString(body map[string]any, field string) (string, error) {
	s, _ := body[field].(string)
	if rest, cut := strings.CutPrefix(s, "ERROR: "); cut {
		return "", fmt.Errorf("%s", rest)
	}
	return s, nil
}

var (
	drivePort string
	driveAddr string
	driveTab  string
)

func init() {
	driveCmd.Flags().StringVar(&drivePort, "port", "9223", "BiDi debug port of a running Waterfox/Firefox")
	driveCmd.Flags().StringVar(&driveAddr, "addr", "127.0.0.1:9224", "address to serve the control port on")
	driveCmd.Flags().StringVar(&driveTab, "tab", "", "substring of the URL of an already-open tab to re-attach to; a fresh tab is opened when empty")
	RootCmd.AddCommand(driveCmd)
}

var driveCmd = &cobra.Command{
	Use:   "drive",
	Short: "Hold a persistent WebDriver BiDi session and serve it over a control port",
	Long: `Hold one long-lived WebDriver BiDi session and tab against a running
Waterfox/Firefox, and expose them over a small local HTTP control port.

Firefox allows ONE active BiDi session and does not release it when the owning
socket drops, so a session per command is a hazard rather than a convenience.
Run this once and point --driver at it: hv eval and hv probe then cost no
session, and a tab closed by hand is repaired in place instead of costing a
browser restart.

  skywire cli hv drive --port 9223 --addr 127.0.0.1:9224 &
  skywire cli hv eval --driver 127.0.0.1:9224 'document.title'

Endpoints: /nav /eval /shoot /health /quit. Screenshots and console dumps land
in the temp directory under names the driver picks; each answer says where.

Needs a browser started with --remote-debugging-port=9223 --remote-allow-origins=*`,
	Run: func(_ *cobra.Command, _ []string) {
		err := bidi.Serve(context.Background(), drivePort, driveAddr, driveTab, func(tab string) {
			cmdutil.Printf("driving BiDi :%s (tab %s), control on http://%s\n", drivePort, tab, driveAddr)
		})
		if err != nil {
			cmdutil.Eprintln(err)
			cmdutil.Exit(1)
		}
	},
}

// probeBiDi is `hv probe` for Firefox. BiDi has no renderer crash event, so a dead content
// process only shows as a quiet stream.
func probeBiDi() error {
	start := time.Now()
	at := func() string { return fmt.Sprintf("[%6dms]", time.Since(start).Milliseconds()) }
	var mu sync.Mutex
	var faults []string

	return withBiDi(probePort, tabFresh, time.Duration(probeSeconds+30)*time.Second, func(d *bidi.Driver) error {
		d.OnEvent(func(m bidi.Msg) {
			if f := printBiDiEvent(at(), m, d.Tab()); f != "" {
				mu.Lock()
				faults = append(faults, f)
				mu.Unlock()
			}
		})
		if err := d.Subscribe("browsingContext.load", "browsingContext.domContentLoaded"); err != nil {
			cmdutil.Printf("%s could not subscribe to load events: %v\n", at(), err)
		}
		if probeNavigate != "" {
			if err := d.Navigate(probeNavigate); err != nil {
				cmdutil.Printf("%s navigate: %v\n", at(), err)
			}
		}
		var result string
		var gotResult bool
		if probeEval != "" {
			out, err := d.Eval(probeEval)
			if err != nil {
				cmdutil.Printf("%s eval: %v\n", at(), err)
			} else {
				result, gotResult = out, true
				cmdutil.Printf("%s result %s\n", at(), result)
			}
		}
		// An exception from a timer or promise lands late, so --fail-on-fault watches all --seconds.
		if probeFailOnFault {
			if rest := time.Until(start.Add(time.Duration(probeSeconds) * time.Second)); rest > 0 {
				time.Sleep(rest)
			}
		}
		mu.Lock()
		seen := append([]string(nil), faults...)
		mu.Unlock()
		return probeVerdict(seen, result, gotResult)
	})
}

// printBiDiEvent renders an event from tab want, naming only uncaught script errors as
// faults. Filter by context, since a BiDi subscription hears every tab.
func printBiDiEvent(at string, m bidi.Msg, want string) string {
	clip := func(s string, n int) string {
		if len(s) > n {
			return s[:n] + "…"
		}
		return s
	}
	// An event that names no context — a worker realm, say — is kept: dropping
	// what cannot be attributed would hide the failures hardest to find.
	mine := func(got string) bool { return want == "" || got == "" || got == want }

	switch m.Method {
	case "log.entryAdded":
		var p struct {
			Type   string `json:"type"`
			Level  string `json:"level"`
			Text   string `json:"text"`
			Method string `json:"method"`
			Source struct {
				Context string `json:"context"`
			} `json:"source"`
		}
		if json.Unmarshal(m.Params, &p) != nil || !mine(p.Source.Context) {
			return ""
		}
		if p.Type == "javascript" {
			cmdutil.Printf("%s EXCEPTION %s\n", at, clip(p.Text, 400))
			return "uncaught exception: " + p.Text
		}
		name := p.Method
		if name == "" {
			name = p.Level
		}
		cmdutil.Printf("%s console.%s %s\n", at, name, clip(p.Text, 300))
	case "browsingContext.domContentLoaded", "browsingContext.load":
		var p struct {
			Context string `json:"context"`
		}
		if json.Unmarshal(m.Params, &p) != nil || !mine(p.Context) {
			return ""
		}
		if m.Method == "browsingContext.load" {
			cmdutil.Printf("%s load event\n", at)
		} else {
			cmdutil.Printf("%s DOMContentLoaded\n", at)
		}
	}
	return ""
}

// probeViaDriver probes through `hv drive`, which returns collected console only. It cannot
// tell uncaught from logged errors, so --fail-on-fault is refused.
func probeViaDriver() error {
	if probeFailOnFault {
		return fmt.Errorf("--fail-on-fault needs the event stream; drop --driver, or gate on --expect")
	}
	timeout := time.Duration(probeSeconds+30) * time.Second
	q := url.Values{"wait": {fmt.Sprint(probeSeconds)}}
	if probeNavigate != "" {
		q.Set("url", probeNavigate)
	}
	if probeEval != "" {
		q.Set("eval", probeEval)
	}
	body, err := driverGet(probeDriver, "/nav", q, timeout)
	if err != nil {
		return err
	}
	if warn, ok := body["warning"].(string); ok && warn != "" {
		cmdutil.Printf("navigate: %s\n", warn)
	}
	if con, _ := body["console"].(string); con != "" {
		cmdutil.Println(con)
	}
	if png, _ := body["png"].(string); png != "" {
		cmdutil.Printf("screenshot %s\n", png)
	}
	result, err := driverString(body, "eval")
	if err != nil {
		return err
	}
	gotResult := probeEval != "" && result != ""
	if gotResult {
		cmdutil.Printf("result %s\n", result)
	}
	return probeVerdict(nil, result, gotResult)
}
