// Package clihv cmd/skywire-cli/commands/hv/probe.go c4-vis-cli
//
// `hv probe` streams one page load's console, exceptions, crashes and progress, to tell why
// a tab does not answer. Without --ws it opens a fresh tab.
package clihv

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/coder/websocket"
	"github.com/spf13/cobra"
)

var (
	probePort        string
	probeWS          string
	probeNavigate    string
	probeEval        string
	probeSeconds     int
	probeFailOnFault bool
	probeExpect      string
	probeBrowser     string
	probeDriver      string
)

func init() {
	probeCmd.Flags().StringVar(&probePort, "port", "9222", "debug port of the running browser")
	probeCmd.Flags().StringVar(&probeBrowser, "browser", "auto", "protocol to speak: auto, cdp (Chromium/Brave) or bidi (Waterfox/Firefox)")
	probeCmd.Flags().StringVar(&probeDriver, "driver", "", "control port of a running \"hv drive\", e.g. 127.0.0.1:9224 — probes through its session instead of opening one")
	probeCmd.Flags().StringVar(&probeWS, "ws", "", "webSocketDebuggerUrl of an existing target; a fresh tab is opened when empty")
	probeCmd.Flags().StringVar(&probeNavigate, "navigate", "", "URL to load while watching")
	probeCmd.Flags().StringVar(&probeEval, "eval", "", "expression to evaluate; the stream is printed until the result arrives")
	probeCmd.Flags().IntVar(&probeSeconds, "seconds", 60, "how long to watch")
	probeCmd.Flags().BoolVar(&probeFailOnFault, "fail-on-fault", false,
		"exit non-zero if an uncaught exception or a renderer crash is seen — turns this watch into a CI gate. Implies watching for the full --seconds, so a fault thrown from a timer or promise after --eval returns is still caught")
	probeCmd.Flags().StringVar(&probeExpect, "expect", "",
		"require the --eval result to contain this substring; exit non-zero if it does not, or if no result arrives before --seconds elapse")
	RootCmd.AddCommand(probeCmd)
}

var probeCmd = &cobra.Command{
	Use:   "probe",
	Short: "Watch a page load and stream console, exceptions and crashes",
	Long: `Watch one page and stream what it reports: console output, uncaught
exceptions, renderer crashes, execution contexts and load progress.

Use it when a tab stops answering. "hv eval returned nothing" cannot
distinguish a busy main thread from a missing execution context, a stalled
navigation or a dead renderer; this can.

Chromium/Brave is watched over CDP, Waterfox/Firefox over WebDriver BiDi; the
protocol is detected from --port unless --browser says otherwise. BiDi reports
no renderer-crash event, so --fail-on-fault there gates on uncaught exceptions
alone.

Needs a browser started with --remote-debugging-port.`,
	Run: func(_ *cobra.Command, _ []string) {
		if err := probeRun(); err != nil {
			cmdutil.Eprintln(err)
			cmdutil.Exit(1)
		}
	},
}

func probeRun() error {
	if probeNavigate == "" && probeEval == "" {
		return fmt.Errorf("give --navigate or --eval (or both)")
	}
	if probeDriver != "" {
		if probeWS != "" {
			return fmt.Errorf("--driver and --ws address different browsers; give one or the other")
		}
		if probeBrowser == protoCDP {
			return fmt.Errorf("--driver speaks BiDi; --browser cdp cannot go through it")
		}
		return probeViaDriver()
	}
	// A --ws target is a CDP address by construction: BiDi has no per-target
	// websocket, so there is nothing to detect when one is given.
	if probeWS == "" {
		proto, err := resolveProto(probeBrowser, probePort)
		if err != nil {
			return err
		}
		if proto == protoBiDi {
			return probeBiDi()
		}
	}
	wsURL := probeWS
	var opened string
	if wsURL == "" {
		tab, err := newTab(probePort)
		if err != nil {
			return err
		}
		wsURL, opened = tab.WS, tab.ID
		defer func() { _ = closeTab(probePort, opened) }() //nolint:errcheck
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(probeSeconds+15)*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("cdp dial: %w", err)
	}
	defer c.Close(websocket.StatusNormalClosure, "") //nolint:errcheck
	c.SetReadLimit(64 << 20)

	id := 0
	start := time.Now()
	send := func(method string, params map[string]any) int {
		id++
		if params == nil {
			params = map[string]any{}
		}
		b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params}) //nolint:errcheck
		_ = c.Write(ctx, websocket.MessageText, b)                                         //nolint:errcheck
		return id
	}
	at := func() string { return fmt.Sprintf("[%6dms]", time.Since(start).Milliseconds()) }

	send("Runtime.enable", nil)
	send("Page.enable", nil)
	send("Log.enable", nil)
	send("Inspector.enable", nil)
	if probeNavigate != "" {
		send("Page.navigate", map[string]any{"url": probeNavigate})
	}
	wantID := 0
	if probeEval != "" {
		wantID = send("Runtime.evaluate", map[string]any{
			"expression": probeEval, "returnByValue": true, "awaitPromise": true,
		})
	}

	deadline := time.Now().Add(time.Duration(probeSeconds) * time.Second)
	var faults []string
	var evalResult string
	var gotResult bool
	for time.Now().Before(deadline) {
		_, data, err := c.Read(ctx)
		if err != nil {
			// A watch that runs out its clock is the normal ending, not a fault.
			cmdutil.Printf("%s stream ended: %v\n", at(), err)
			return probeVerdict(faults, evalResult, gotResult)
		}
		var m probeMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		printProbeEvent(at(), m)
		if f := probeFault(m); f != "" {
			faults = append(faults, f)
		}
		if wantID != 0 && m.ID == wantID {
			evalResult, gotResult = string(m.Result), true
			cmdutil.Printf("%s result %s\n", at(), evalResult)
			// A late timer or promise exception must count, so --fail-on-fault watches all --seconds.
			if !probeFailOnFault {
				return probeVerdict(faults, evalResult, gotResult)
			}
		}
	}
	return probeVerdict(faults, evalResult, gotResult)
}

// probeFault names an uncaught exception or dead renderer. Console noise is not a fault,
// since pages log errors they handled.
func probeFault(m probeMsg) string {
	switch m.Method {
	case "Runtime.exceptionThrown":
		d := m.Params.ExceptionDetails.Exception.Description
		if d == "" {
			d = m.Params.ExceptionDetails.Text
		}
		return "uncaught exception: " + d
	case "Inspector.targetCrashed":
		return "renderer crashed"
	}
	return ""
}

// probeVerdict turns the watch into an exit status. It always succeeds without --expect or
// --fail-on-fault.
func probeVerdict(faults []string, result string, gotResult bool) error {
	if probeExpect != "" {
		if !gotResult {
			return fmt.Errorf("--expect %q: the evaluation returned no result within %ds", probeExpect, probeSeconds)
		}
		if !strings.Contains(result, probeExpect) {
			return fmt.Errorf("--expect %q not found in result: %s", probeExpect, result)
		}
	}
	if probeFailOnFault && len(faults) > 0 {
		return fmt.Errorf("%d page fault(s): %s", len(faults), strings.Join(faults, "; "))
	}
	return nil
}

// probeMsg is the slice of the CDP event shape this reads.
type probeMsg struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Params struct {
		Type string `json:"type"`
		Args []struct {
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"args"`
		ExceptionDetails struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
		Entry struct {
			Level string `json:"level"`
			Text  string `json:"text"`
		} `json:"entry"`
		Name string `json:"name"`
	} `json:"params"`
}

func printProbeEvent(at string, m probeMsg) {
	clip := func(s string, n int) string {
		if len(s) > n {
			return s[:n] + "…"
		}
		return s
	}
	switch m.Method {
	case "Runtime.consoleAPICalled":
		parts := make([]string, 0, len(m.Params.Args))
		for _, a := range m.Params.Args {
			s := a.Description
			if a.Value != nil {
				s = fmt.Sprint(a.Value)
			}
			parts = append(parts, s)
		}
		cmdutil.Printf("%s console.%s %s\n", at, m.Params.Type, clip(strings.Join(parts, " "), 300))
	case "Runtime.exceptionThrown":
		d := m.Params.ExceptionDetails.Exception.Description
		if d == "" {
			d = m.Params.ExceptionDetails.Text
		}
		cmdutil.Printf("%s EXCEPTION %s\n", at, clip(d, 400))
	case "Log.entryAdded":
		cmdutil.Printf("%s log.%s %s\n", at, m.Params.Entry.Level, clip(m.Params.Entry.Text, 300))
	case "Inspector.targetCrashed":
		cmdutil.Printf("%s *** RENDERER CRASHED ***\n", at)
	case "Inspector.detached":
		cmdutil.Printf("%s *** DETACHED: %s ***\n", at, m.Params.Name)
	case "Runtime.executionContextCreated":
		cmdutil.Printf("%s execution context created\n", at)
	case "Page.loadEventFired":
		cmdutil.Printf("%s load event\n", at)
	case "Page.frameStoppedLoading":
		cmdutil.Printf("%s frame stopped loading\n", at)
	}
}
