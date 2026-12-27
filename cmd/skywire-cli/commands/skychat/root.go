// Package cliskychat cmd/skywire-cli/commands/skychat/root.go c4-vis-cli
package cliskychat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/pkg/cipher"
)

var (
	httpAddr  string
	recipient string
	message   string
	// sendNet and listenNet must stay separate variables. cobra writes a flag's default into
	// its variable, so sharing one let listen's "" default clobber send's "skynet".
	sendNet      string
	sendWait     time.Duration
	sendRetries  int
	sendVerbose  bool
	sendVia      string // --via tcp://<pk>@host:port (bypasses local chat-app)
	tcpViaSK     string // --sk for --via tcp identity
	tcpViaConfig string // -c / --config for --via tcp identity
	listenNet    string
	listenFrom   string
	listenRaw    bool
	historyPeer  string
	historyLimit int
	historySince string
)

func init() {
	RootCmd.PersistentFlags().StringVar(&httpAddr, "addr", "127.0.0.1:8001", "skychat HTTP address")

	bridgeTelegramFlags()
	RootCmd.AddCommand(
		sendCmd,
		bridgeCmd,
		listenCmd,
		eventsCmd,
		chatCmd,
		historyCmd,
		statusCmd,
		aliasCmd,
		channelCmd,
		profileCmd,
		pinCmd,
		unpinCmd,
	)
	channelFlagsSetup()
	profileFlagsSetup()
	groupMentionSetup()

	sendCmd.Flags().StringVarP(&recipient, "to", "t", "", "recipient public key (optional when --via tcp://<pk>@host:port is set — the PK in --via is used)")
	sendCmd.Flags().StringVarP(&message, "msg", "m", "", "message to send (required)")
	sendCmd.Flags().StringVarP(&sendNet, "net", "n", "skynet", "network type: skynet or dmsg")
	sendCmd.Flags().DurationVarP(&sendWait, "wait", "w", 5*time.Second, "wait for peer-receipt ack up to this duration (e.g. 5s, 30s); 0 disables wait and returns success on WriteFrame (fire-and-forget). Default 5s gives delivery confirmation.")
	sendCmd.Flags().IntVarP(&sendRetries, "retries", "r", 1, "extra retry attempts on HTTP/transport failure. 0 disables retry. Each retry waits 200ms × attempt before retrying. Ack timeouts (peer-side failures with --wait) are NOT retried.")
	sendCmd.Flags().BoolVar(&sendVerbose, "verbose", false, "surface per-layer detail to stderr: POST request URL+payload, HTTP response status+headers, ack timing, /status counter deltas (outbound_msg_count / fail / retry / fallback). Use to debug send failures.")
	sendCmd.Flags().StringVar(&sendVia, "via", "", "bypass local chat-app and dial the remote chat-app directly via noise-TCP: tcp://<pk>@host:port. Survives visor / dmsg outages. Use --sk / -c / DMSGCURL_SK for identity. When set, --to becomes optional (the PK in --via is used).")
	sendCmd.Flags().StringVar(&tcpViaSK, "sk", "", "identity SK for --via tcp (hex). Overrides env + config.")
	sendCmd.Flags().StringVarP(&tcpViaConfig, "config", "c", "", "skywire.json path — only sk field read, for --via tcp identity")
	// --to is not MarkFlagRequired because --via tcp://<pk>@host:port carries the PK.
	// Run enforces that one of the two is given.
	sendCmd.MarkFlagRequired("msg") //nolint:errcheck,gosec

	listenCmd.Flags().StringVarP(&listenNet, "net", "n", "", "filter by network type (optional; default = all)")
	listenCmd.Flags().StringVar(&listenFrom, "from", "", "filter by sender public key (optional; full hex PK)")
	// --raw and --json are exclusive. The default escapes \n and \r to keep one line per
	// event (see escape.go).
	listenCmd.Flags().BoolVar(&listenRaw, "raw", false, "emit unescaped multi-line message bodies (humans reading directly; not safe for line-based log aggregators)")

	historyCmd.Flags().StringVar(&historyPeer, "peer", "", "filter by peer public key (optional; full hex PK)")
	historyCmd.Flags().IntVar(&historyLimit, "limit", 100, "max messages to return (1-1000)")
	historyCmd.Flags().StringVar(&historySince, "since", "", "only return messages newer than this duration (e.g. 1h, 30m, 24h)")

	chatCmd.Flags().StringVarP(&recipient, "to", "t", "", "recipient public key (optional; TUI prompts for it if omitted)")
	chatCmd.Flags().StringVarP(&sendNet, "net", "n", "skynet", "network type for outgoing messages: skynet or dmsg")
	// --to is not required on purpose. An empty recipient opens the TUI's "pick a peer" mode,
	// which needs a valid PK before the chat view.
}

// RootCmd contains skychat commands
var RootCmd = &cobra.Command{
	Use:   "skychat",
	Short: "Skychat messaging",
	Long:  "Send and receive messages via skychat.",
}

var sendCmd = &cobra.Command{
	Use:   "send",
	Short: "Send a message",
	Long: `Send a message to a remote public key via skychat.

Default semantics (--wait=5s): the message is wrapped in a chat-msg
envelope with a unique id and the command waits up to 5 seconds for
the peer's chat-app to send a chat-ack envelope back. Success means
the peer's chat-app actually received and processed the message —
not just that the local visor handed it to its transport.

With --wait=0 the command returns success on WriteFrame (fire-and-
forget), useful for automation that doesn't care whether the peer
received the message. Pre-2026-05-14 default behavior.

With --wait=DURATION (non-zero, non-default) waits that long for an
ack instead of 5s. Server clamps --wait to [100ms, 60s]; values
outside that range are normalized server-side.

Outcomes (--wait > 0):

  acked within DURATION: command prints "Acked by <pk> in <ms>ms"
                         and exits 0.
  timeout:               command prints "Send to <pk> via <net> not
                         acked: <reason>" and exits 1.
  peer on old binary:    --wait will time out because the chat-msg
                         envelope is interpreted as plain JSON text
                         by pre-2026-05-12 peers. The message was
                         delivered but the peer can't ack. Use
                         --wait=0 against known-old peers.`,
	Run: func(cmd *cobra.Command, _ []string) {
		// The recipient comes from --to (alias lookup) or from the --via URL, and sendViaTCP
		// checks that they match if both are set.
		internal.CheckDirectViaScheme(cmd.Flags(), sendVia, "a direct noise-TCP target (tcp://<pk>@host:port)")
		if recipient == "" && sendVia == "" {
			internal.PrintFatalError(cmd.Flags(),
				errors.New("either --to <pk> or --via tcp://<pk>@host:port is required"))
		}
		var pk cipher.PubKey
		var err error
		if recipient != "" {
			pk, err = resolveTarget(recipient)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
		} else {
			// --via supplies the PK, parsed here for the verbose log and the "Acked by <pk>" line.
			var rpk cipher.PubKey
			rpk, _, err = parseViaTCPSpec(sendVia)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			pk = rpk
		}
		// --via bypasses the local chat-app and dials the remote's noise-TCP listener directly.
		// --net is ignored here, and the noise XK handshake pins the PK from --via, not --to.
		if sendVia != "" {
			errOut := cmd.ErrOrStderr()
			if sendVerbose {
				fmt.Fprintf(errOut, "[verbose] via: %s\n", sendVia)                           //nolint:errcheck
				fmt.Fprintf(errOut, "[verbose] msg bytes: %d\n", len(message))                //nolint:errcheck
				fmt.Fprintf(errOut, "[verbose] wait timeout: %s\n", sendWait)                 //nolint:errcheck
				fmt.Fprintf(errOut, "[verbose] mode: noise-TCP direct (no local chat-app)\n") //nolint:errcheck
			}
			ack, err := sendViaTCP(sendVia, recipient, message, sendWait)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			if sendWait > 0 {
				if ack != nil && ack.Acked {
					internal.PrintOutput(cmd.Flags(), nil,
						fmt.Sprintf("Acked by %s in %dms (id=%s, via tcp)\n", pk.String(), ack.MS, ack.ID))
					return
				}
				reason := "no ack"
				if ack != nil && ack.Reason != "" {
					reason = ack.Reason
				}
				internal.PrintFatalError(cmd.Flags(),
					fmt.Errorf("send to %s via tcp not acked: %s", pk.String(), reason))
			}
			internal.PrintOutput(cmd.Flags(), nil,
				fmt.Sprintf("Message sent to %s via tcp\n", pk.String()))
			return
		}
		if err := validateNetwork(sendNet); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		// Retry only HTTP or transport failures. Retrying an ack timeout could deliver twice to
		// a slow peer, and a peer on the old unframed binary times out every time.
		attempts := max(sendRetries+1, 1)
		errOut := cmd.ErrOrStderr()
		var preCounters *statusCounters
		if sendVerbose {
			fmt.Fprintf(errOut, "[verbose] target: %s\n", pk.String())                    //nolint:errcheck
			fmt.Fprintf(errOut, "[verbose] network: %s\n", sendNet)                       //nolint:errcheck
			fmt.Fprintf(errOut, "[verbose] msg bytes: %d\n", len(message))                //nolint:errcheck
			fmt.Fprintf(errOut, "[verbose] wait timeout: %s\n", sendWait)                 //nolint:errcheck
			fmt.Fprintf(errOut, "[verbose] retries on transport fail: %d\n", attempts)    //nolint:errcheck
			fmt.Fprintf(errOut, "[verbose] chat-app addr: http://%s/message\n", httpAddr) //nolint:errcheck
			if c, err := fetchStatusCounters(httpAddr); err == nil {
				preCounters = c
				fmt.Fprintf(errOut, "[verbose] pre-send counters: %s\n", c.summary()) //nolint:errcheck
			} else {
				fmt.Fprintf(errOut, "[verbose] pre-send counters: <fetch failed: %v>\n", err) //nolint:errcheck
			}
		}
		var ack *AckResponse
		for i := range attempts {
			if sendVerbose && i > 0 {
				fmt.Fprintf(errOut, "[verbose] retry attempt %d/%d (backoff fired)\n", i+1, attempts) //nolint:errcheck
			}
			ack, err = postMessage(httpAddr, pk.String(), message, sendNet, sendWait)
			if sendVerbose {
				if err != nil {
					fmt.Fprintf(errOut, "[verbose] attempt %d: error: %v\n", i+1, err) //nolint:errcheck
				} else if ack != nil {
					fmt.Fprintf(errOut, "[verbose] attempt %d: ack=%v ms=%d id=%s reason=%q\n", i+1, ack.Acked, ack.MS, ack.ID, ack.Reason) //nolint:errcheck
				} else {
					fmt.Fprintf(errOut, "[verbose] attempt %d: post OK (fire-and-forget, no ack)\n", i+1) //nolint:errcheck
				}
			}
			if err == nil {
				break
			}
			if !sendRepeatable(err) {
				break
			}
			if i+1 < attempts {
				backoff := time.Duration(200*(i+1)) * time.Millisecond
				time.Sleep(backoff)
			}
		}
		if sendVerbose && preCounters != nil {
			if c, err := fetchStatusCounters(httpAddr); err == nil {
				fmt.Fprintf(errOut, "[verbose] post-send counters: %s\n", c.summary()) //nolint:errcheck
				fmt.Fprintf(errOut, "[verbose] delta: %s\n", c.delta(preCounters))     //nolint:errcheck
			}
		}
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if ack != nil && ack.Parked {
			internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("%s is offline. Message parked on inbox host %s (id=%s)\n", pk.String(), ack.Host, ack.ID))
			return
		}
		if sendWait > 0 {
			if ack != nil && ack.Acked {
				internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("Acked by %s in %dms (id=%s)\n", pk.String(), ack.MS, ack.ID))
			} else {
				reason := "no ack"
				if ack != nil && ack.Reason != "" {
					reason = ack.Reason
				}
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("send to %s via %s not acked: %s", pk.String(), sendNet, reason))
			}
			return
		}
		internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("Message sent to %s via %s\n", pk.String(), sendNet))
	},
}

var historyCmd = &cobra.Command{
	Use:   "history",
	Short: "Print persisted message history",
	Long: `Print the locally persisted message history.

Recovery path for missed messages: when the listener is down (visor
restart, shell filter ate the events, the agent driver missed a
notification), the history store still has them. This command reads
straight from the chat-app's /history HTTP endpoint and prints the
result.

Filters:
  --peer  <PK>     only this peer's messages (full hex PK)
  --limit N        max messages to return (default 100, max 1000)
  --since DURATION client-side filter: drop messages older than this
                   (e.g. 1h, 30m, 24h, 168h for a week)

With --json: prints {ts, peer, from, outgoing, text} per line (NDJSON,
matches the listen schema as closely as possible). Without --json:
prints "<ISO ts> [in|out @ peer] body" one per line.

Returns an error if the chat-app has persistence disabled.`,
	Run: func(cmd *cobra.Command, _ []string) {
		if historyLimit <= 0 || historyLimit > 1000 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--limit must be 1-1000, got %d", historyLimit))
		}
		if historyPeer != "" {
			pk, err := resolveTarget(historyPeer)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--peer: %w", err))
			}
			historyPeer = pk.Hex()
		}
		var sinceCutoff time.Time
		if historySince != "" {
			d, err := time.ParseDuration(historySince)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid --since duration %q: %w", historySince, err))
			}
			if d < 0 {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--since duration must be positive, got %s", d))
			}
			sinceCutoff = time.Now().Add(-d)
		}

		url := fmt.Sprintf("http://%s/history?limit=%d", httpAddr, historyLimit)
		if historyPeer != "" {
			url += "&peer=" + historyPeer
		}
		resp, err := chatClient.Get(url) //nolint:gosec
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("history fetch: %w", err))
		}
		defer resp.Body.Close() //nolint:errcheck
		if resp.StatusCode == http.StatusServiceUnavailable {
			internal.PrintFatalError(cmd.Flags(), errors.New("skychat history is off: add --persist to the skychat app args with skywire cli visor app args skychat, then restart the app"))
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body) //nolint:errcheck
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("history fetch: server %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		}

		// /history returns a JSON array of history.Message records.
		var msgs []struct {
			Peer      string    `json:"peer"`
			From      string    `json:"from"`
			Outgoing  bool      `json:"outgoing"`
			Text      string    `json:"text"`
			Timestamp time.Time `json:"timestamp"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&msgs); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("decode history: %w", err))
		}

		jsonMode, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
		out := cmd.OutOrStdout()

		for _, m := range msgs {
			if !sinceCutoff.IsZero() && m.Timestamp.Before(sinceCutoff) {
				continue
			}
			if jsonMode {
				ev := struct {
					TS       time.Time `json:"ts"`
					Peer     string    `json:"peer"`
					From     string    `json:"from,omitempty"`
					Outgoing bool      `json:"outgoing"`
					Text     string    `json:"text"`
				}{
					TS:       m.Timestamp,
					Peer:     m.Peer,
					From:     m.From,
					Outgoing: m.Outgoing,
					Text:     m.Text,
				}
				b, _ := json.Marshal(ev)          //nolint:errcheck
				_, _ = out.Write(append(b, '\n')) //nolint:errcheck
			} else {
				dir := "in"
				if m.Outgoing {
					dir = "out"
				}
				peerDisplay := m.Peer
				if alias := lookupAlias(m.Peer); alias != "" {
					peerDisplay = alias
				}
				fmt.Fprintf(out, "%s [%s @ %s] %s\n", m.Timestamp.UTC().Format(time.RFC3339), dir, peerDisplay, internal.TerminalText(m.Text)) //nolint:errcheck
			}
		}
	},
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Probe the skychat app's health",
	Long: `Print a snapshot of the skychat app's runtime health: visor PK,
SSE subscriber count, active peer conns and their PKs, whether
persistence + pairing are enabled.

Operator use: "is my chat app working" without docker exec / ss /
curl gymnastics. Returns 1 + a clear error if the chat-app's HTTP
endpoint isn't reachable.

Default output is human-readable lines; --json emits the raw status
object suitable for scripts.`,
	Run: func(cmd *cobra.Command, _ []string) {
		url := fmt.Sprintf("http://%s/status", httpAddr)
		resp, err := chatClient.Get(url) //nolint:gosec
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("chat app unreachable at %s: %w", httpAddr, err))
		}
		defer resp.Body.Close() //nolint:errcheck
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body) //nolint:errcheck
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("status fetch: server %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		}

		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("status read: %w", err))
		}

		jsonMode, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
		out := cmd.OutOrStdout()

		if jsonMode {
			_, _ = out.Write(raw) //nolint:errcheck
			if len(raw) > 0 && raw[len(raw)-1] != '\n' {
				_, _ = out.Write([]byte{'\n'}) //nolint:errcheck
			}
			return
		}

		var status struct {
			VisorPK            string   `json:"visor_pk"`
			SSESubscribers     int      `json:"sse_subscribers"`
			ActivePeerConns    int      `json:"active_peer_conns"`
			Peers              []string `json:"peers"`
			PersistenceEnabled bool     `json:"persistence_enabled"`
			PairingEnabled     bool     `json:"pairing_enabled"`
			FrameProtoVersion  int      `json:"frame_proto_version"`
			SchemaVersion      string   `json:"schema_version"`
			AppUptimeSec       int64    `json:"app_uptime_sec"`
			InboundMsgCount    uint64   `json:"inbound_msg_count"`
			OutboundMsgCount   uint64   `json:"outbound_msg_count"`
			InboundDropCount   uint64   `json:"inbound_drop_count"`
			LastRxTS           string   `json:"last_rx_ts"`
			LastSendTS         string   `json:"last_send_ts"`
			MaxFileSize        *int64   `json:"max_file_size_bytes"`
			MaxFilesTotal      int64    `json:"max_files_total_bytes"`
			FilesTotalUsed     int64    `json:"files_total_used_bytes"`
			Error              string   `json:"error,omitempty"`
		}
		if err := json.Unmarshal(raw, &status); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("decode status: %w", err))
		}
		fmt.Fprintf(out, "Chat app at %s\n", httpAddr)                            //nolint:errcheck
		fmt.Fprintf(out, "  visor PK:           %s\n", status.VisorPK)            //nolint:errcheck
		fmt.Fprintf(out, "  app uptime:         %ds\n", status.AppUptimeSec)      //nolint:errcheck
		fmt.Fprintf(out, "  frame proto:        v%d\n", status.FrameProtoVersion) //nolint:errcheck
		fmt.Fprintf(out, "  schema:             %s\n", status.SchemaVersion)      //nolint:errcheck
		fmt.Fprintf(out, "  SSE subscribers:    %d\n", status.SSESubscribers)     //nolint:errcheck
		fmt.Fprintf(out, "  active peer conns:  %d\n", status.ActivePeerConns)    //nolint:errcheck
		if len(status.Peers) > 0 {
			for _, p := range status.Peers {
				fmt.Fprintf(out, "    - %s\n", p) //nolint:errcheck
			}
		}
		fmt.Fprintf(out, "  inbound msgs:       %d (drops: %d)\n", status.InboundMsgCount, status.InboundDropCount) //nolint:errcheck
		fmt.Fprintf(out, "  outbound msgs:      %d\n", status.OutboundMsgCount)                                     //nolint:errcheck
		if status.LastRxTS != "" {
			fmt.Fprintf(out, "  last rx:            %s\n", status.LastRxTS) //nolint:errcheck
		}
		if status.LastSendTS != "" {
			fmt.Fprintf(out, "  last send:          %s\n", status.LastSendTS) //nolint:errcheck
		}
		fmt.Fprintf(out, "  persistence:        %v\n", status.PersistenceEnabled) //nolint:errcheck
		fmt.Fprintf(out, "  pairing:            %v\n", status.PairingEnabled)     //nolint:errcheck
		// An older app does not report the limits; say nothing rather than "no limit".
		if status.MaxFileSize != nil {
			fmt.Fprintf(out, "  max file size:      %s\n", fileLimitText(*status.MaxFileSize))                                                          //nolint:errcheck
			fmt.Fprintf(out, "  received files:     %.1f MB used of %s\n", float64(status.FilesTotalUsed)/(1<<20), fileLimitText(status.MaxFilesTotal)) //nolint:errcheck
		}
		if status.Error != "" {
			fmt.Fprintf(out, "  error:              %s\n", status.Error) //nolint:errcheck
		}
	},
}

// fileLimitText renders a byte count from /status in MB, 0 as no limit.
func fileLimitText(n int64) string {
	if n <= 0 {
		return "no limit"
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// validateNetwork accepts only "skynet" or "dmsg", the values the skychat app's /message
// handler accepts.
func validateNetwork(n string) error {
	switch n {
	case "skynet", "dmsg":
		return nil
	}
	return fmt.Errorf("invalid network type %q (use 'skynet' or 'dmsg')", n)
}

// AckResponse is the body the skychat app's /message endpoint returns when wait_ms > 0.
type AckResponse struct {
	Acked  bool   `json:"acked"`
	ID     string `json:"id,omitempty"`
	MS     int64  `json:"ms,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Parked is set when no network reached the peer and the message waits
	// on its dmsg-async inbox host Host.
	Parked bool   `json:"parked,omitempty"`
	Host   string `json:"host,omitempty"`
}

// postMessage POSTs to the skychat app's /message endpoint, with an ack when wait > 0.
// A 504 ack timeout is not an error, it returns an ack with Acked=false.
func postMessage(addr, recipientPK, msg, network string, wait time.Duration) (*AckResponse, error) {
	payload := map[string]any{
		"recipient": recipientPK,
		"message":   msg,
		"network":   network,
	}
	if wait > 0 {
		payload["wait_ms"] = wait.Milliseconds()
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	url := fmt.Sprintf("http://%s/message", addr)
	// The client timeout is wait + 5s, so a hung server cannot block the CLI and the
	// server's own timeout fires first.
	hc := &http.Client{Transport: chatTransport, Timeout: wait + 5*time.Second}
	if wait <= 0 {
		hc.Timeout = 30 * time.Second
	}
	resp, err := hc.Post(url, "application/json", bytes.NewReader(body)) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("post: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	// 504 carries a non-nil AckResponse{Acked:false, Reason:"timeout"}
	// — surfaced to the caller, not treated as a server error.
	if resp.StatusCode == http.StatusGatewayTimeout {
		var ack AckResponse
		if err := json.NewDecoder(resp.Body).Decode(&ack); err == nil {
			return &ack, nil
		}
		return &AckResponse{Acked: false, Reason: "timeout"}, nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if resp.StatusCode == http.StatusAccepted {
			var ack AckResponse
			if err := json.NewDecoder(resp.Body).Decode(&ack); err != nil {
				return nil, fmt.Errorf("decode parked reply: %w", err)
			}
			return &ack, nil
		}
		if wait > 0 {
			var ack AckResponse
			if err := json.NewDecoder(resp.Body).Decode(&ack); err != nil {
				return nil, fmt.Errorf("decode ack: %w", err)
			}
			return &ack, nil
		}
		return nil, nil
	}
	var errBody bytes.Buffer
	_, _ = errBody.ReadFrom(resp.Body) //nolint:errcheck
	return nil, &sendRefusedError{fmt.Sprintf("server error %d: %s", resp.StatusCode, strings.TrimSpace(errBody.String()))}
}

// Listen reconnect backoff doubles from min, short enough for a visor restart, up to max
// so a dead visor is not hammered. A successful connect resets it.
const (
	minReconnectDelay = 1 * time.Second
	maxReconnectDelay = 30 * time.Second
)

var listenCmd = &cobra.Command{
	Use:   "listen",
	Short: "Listen for incoming messages",
	Long: `Connect to skychat SSE endpoint and display incoming messages.

Reconnects automatically when the connection drops (e.g. the visor
restarts). Exit with Ctrl+C.

Output modes (mutually exclusive — passing both --raw and --json
errors out):
  text (default): one line per event, format "[sender[/net]] body" for
    inbound messages, "[>sender[/net]] body" for outbound mirrors and
    other non-inbound directions; reconnect errors to stderr. With
    --persist on the chat app, the stored messages come first, as
    "[history <time> sender[/net]] body".
    Embedded newlines and carriage returns in the body are escaped to
    the literal two-character sequences \n / \r so every event is
    exactly ONE line of stdout. This is the mode agents and log-line
    aggregators should use — otherwise a multi-line chat body would
    fragment into N stdout events.
  --raw: same text format, but the body is NOT escaped. Use this when
    a human is reading the output directly and wants the original
    multi-line layout. Not safe for monitor harnesses that treat each
    line as a separate event.
  --json: one JSON object per stdout line (NDJSON). Bodies pass through
    JSON's native string encoding (\n, \r, etc are escaped by the JSON
    encoder), so this mode is also one-line-per-event. Event types:
    {"type":"banner",...}    once at startup (addr + filter context)
    {"type":"msg",...}       a message; fields: ts, from, net, body, dir,
                             and "history":true on a stored one
    {"type":"reconnect",...} SSE stream is being re-opened; fields: ts, err, delay_ms
    {"type":"error",...}     unparseable / unexpected; fields: ts, err
    Errors do NOT go to stderr in JSON mode — every signal is on stdout
    with a "type" tag so consumers can demux without merging two streams.

Direction field ("dir") on msg events:
  "in"   — message received from a peer.
  "out"  — local visor sent the message; mirror surfaced so headless
           listeners see a complete transcript. NOTE: "out" means the
           framed payload was handed to the skywire transport (WriteFrame
           returned without error). It does NOT mean the peer's chat-app
           has received or processed the message. Peer-app receipt-ack
           is a deferred protocol feature (msg-id + chat-ack envelope);
           do not treat "dir":"out" as delivery confirmation.
  Future values ("relay", "group-in", "group-out") may appear as group
  and relay flows land; consumers should treat unknown dir values as
  non-inbound rather than rejecting them.

Filters:
  --net   skynet|dmsg      surface only that transport's messages
  --from  <PK hex>         surface only this sender (handy for N-way
                           channels; filter applies before output)`,
	Run: func(cmd *cobra.Command, _ []string) {
		// Empty listenNet means "all"; if set, only print messages
		// whose network field matches.
		netFilter := listenNet
		if netFilter != "" {
			if err := validateNetwork(netFilter); err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
		}
		// --from accepts either a 66-hex PK or an alias name. Resolve
		// up front and convert to the canonical hex form server-side.
		if listenFrom != "" {
			pk, err := resolveTarget(listenFrom)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--from: %w", err))
			}
			listenFrom = pk.Hex()
		}

		jsonMode, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
		if jsonMode && listenRaw {
			internal.PrintFatalError(cmd.Flags(), errors.New("--raw and --json are mutually exclusive"))
		}
		out := cmd.OutOrStdout()
		errOut := cmd.ErrOrStderr()

		url := fmt.Sprintf("http://%s/sse", httpAddr)

		if jsonMode {
			emitJSON(out, listenEvent{
				Type:   evtBanner,
				TS:     time.Now().UTC(),
				Addr:   httpAddr,
				Schema: listenSchemaVersion,
				Net:    netFilter,
				From:   listenFrom,
			})
		} else {
			fmt.Fprintf(out, "Listening for messages from %s", httpAddr) //nolint:errcheck
			if netFilter != "" {
				fmt.Fprintf(out, " (net=%s)", netFilter) //nolint:errcheck
			}
			if listenFrom != "" {
				fmt.Fprintf(out, " (from=%s)", listenFrom) //nolint:errcheck
			}
			fmt.Fprint(out, "\nPress Ctrl+C to stop\n\n") //nolint:errcheck
		}

		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}

		delay := minReconnectDelay
		var shownUntil time.Time
		for {
			err := streamSSEOnce(ctx, out, url, netFilter, listenFrom, jsonMode, listenRaw, &shownUntil)
			if ctx.Err() != nil {
				// Caller hit Ctrl+C; exit cleanly.
				return
			}
			if err == nil {
				// Server closed the stream cleanly; treat as a
				// reconnect prompt rather than an error.
				delay = minReconnectDelay
			} else {
				if jsonMode {
					emitJSON(out, listenEvent{
						Type:    evtReconnect,
						TS:      time.Now().UTC(),
						Err:     err.Error(),
						DelayMS: delay.Milliseconds(),
					})
				} else {
					fmt.Fprintf(errOut, "skychat listen: %v (reconnecting in %s)\n", err, delay) //nolint:errcheck
				}
			}

			// Sleep before retry, but honor Ctrl+C while sleeping.
			t := time.NewTimer(delay)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				return
			}

			// Exponential backoff up to maxReconnectDelay.
			delay *= 2
			if delay > maxReconnectDelay {
				delay = maxReconnectDelay
			}
		}
	},
}

// listenEvent is the NDJSON line emitted by listen --json. Adding fields is compatible,
// but changing or removing one needs a wire-version bump.
type listenEvent struct {
	Type string    `json:"type"`
	TS   time.Time `json:"ts"`

	// Banner-only.
	Addr   string `json:"addr,omitempty"`
	Schema string `json:"schema,omitempty"` // listen-output schema version (currently "v1")

	// Msg-only.
	ID        string `json:"id,omitempty"`         // stable per-event identifier; used by send-ack to correlate
	From      string `json:"from,omitempty"`       // local side: own PK on dir:out, peer PK on dir:in
	FromAlias string `json:"from_alias,omitempty"` // resolved alias for From (consumer-side, best-effort)
	To        string `json:"to,omitempty"`         // dir:out only — peer the message was sent to
	ToAlias   string `json:"to_alias,omitempty"`   // resolved alias for To (consumer-side, best-effort)
	Net       string `json:"net,omitempty"`
	Body      string `json:"body,omitempty"`
	Dir       string `json:"dir,omitempty"` // "in" | "out" | future: "relay" | "group-in" | "group-out"
	Len       int    `json:"len,omitempty"` // body byte length, surfaced for size-debug w/o re-parsing
	History   bool   `json:"history,omitempty"`

	// Reconnect / error.
	Err     string `json:"err,omitempty"`
	DelayMS int64  `json:"delay_ms,omitempty"`
}

// listenSchemaVersion is the CLI-side view of the wire-shape version.
// Mirrors what the chat app emits in /status as "schema_version".
const listenSchemaVersion = "v1"

const (
	evtBanner    = "banner"
	evtMsg       = "msg"
	evtReconnect = "reconnect"
	evtError     = "error"
)

// emitJSON writes one NDJSON line and ignores errors, since nothing useful can be done
// if stdout is broken.
func emitJSON(w io.Writer, ev listenEvent) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	b = append(b, '\n')
	_, _ = w.Write(b) //nolint:errcheck
}

// streamSSEOnce drains one SSE connection and returns nil on a clean end. raw keeps newlines
// and jsonMode supersedes it. Stored messages up to shownUntil, the last end, are skipped.
func streamSSEOnce(ctx context.Context, out io.Writer, url, netFilter, fromFilter string, jsonMode, raw bool, shownUntil *time.Time) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build SSE request: %w", err)
	}
	resp, err := chatClient.Do(req)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server returned status %d", resp.StatusCode)
	}
	until := *shownUntil
	defer func() { *shownUntil = time.Now() }()

	scanner := bufio.NewScanner(resp.Body)
	// The default 64KB Scanner limit can split a 64KB skychat frame once SSE wraps it.
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		var msg sseMessage
		if err := json.Unmarshal([]byte(data), &msg); err != nil {
			if jsonMode {
				emitJSON(out, listenEvent{
					Type: evtError,
					TS:   time.Now().UTC(),
					Err:  fmt.Sprintf("unparseable SSE data: %s", data),
				})
			} else {
				fmt.Fprintf(out, "Raw: %s\n", internal.TerminalText(data)) //nolint:errcheck
			}
			continue
		}
		msg.normalize()
		if msg.repeated(until) {
			continue
		}
		if netFilter != "" && msg.Network != "" && msg.Network != netFilter {
			continue
		}
		if fromFilter != "" && msg.Sender != fromFilter {
			continue
		}

		history := msg.History == "true"
		if jsonMode {
			ev := listenEvent{
				Type:    evtMsg,
				TS:      time.Now().UTC(),
				ID:      msg.ID,
				From:    msg.Sender,
				To:      msg.To,
				Net:     msg.Network,
				Body:    msg.Message,
				Dir:     msg.Dir,
				Len:     msg.Len,
				History: history,
			}
			if history && !msg.TS.IsZero() {
				ev.TS = msg.TS.UTC()
			}
			// Add the addressbook alias for the PK if there is one. It is empty when unknown.
			if alias := lookupAlias(msg.Sender); alias != "" {
				ev.FromAlias = alias
			}
			if alias := lookupAlias(msg.To); alias != "" {
				ev.ToAlias = alias
			}
			emitJSON(out, ev)
		} else {
			netSuffix := ""
			if msg.Network != "" {
				netSuffix = "/" + msg.Network
			}
			// ">" marks anything that is not a normal inbound event, such as the outgoing mirror.
			dirPrefix := ""
			if msg.Dir != "in" {
				dirPrefix = ">"
			}
			if history {
				dirPrefix = "history " + msg.TS.UTC().Format(time.RFC3339) + " " + dirPrefix
			}
			// Reverse-resolve the sender PK to a friendlier alias for
			// display. Falls back to the hex PK when no alias matches.
			display := msg.Sender
			if alias := lookupAlias(msg.Sender); alias != "" {
				display = alias
			}
			body := msg.Message
			if raw {
				body = internal.TerminalText(body)
			} else {
				body = escapeForOneLine(body)
			}
			fmt.Fprintf(out, "[%s%s%s] %s\n", dirPrefix, display, netSuffix, body) //nolint:errcheck
		}
	}
	// Treat a lost connection or canceled context as a normal end of stream so the caller
	// retries quietly. Real errors such as a malformed frame still return.
	if err := scanner.Err(); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || ctx.Err() != nil {
			return nil
		}
		return err
	}
	return nil
}
