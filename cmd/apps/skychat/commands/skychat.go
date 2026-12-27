// Package commands cmd/apps/skychat/commands/skychat.go c4-app-chat
package commands

import (
	"context"
	cryptoRand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"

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
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/dm"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/skychat/message"
	"github.com/skycoin/skywire/pkg/skychat/privacy"
	"github.com/skycoin/skywire/pkg/skyenv"
)

var r = netutil.NewRetrier(nil, 50*time.Millisecond, netutil.DefaultMaxBackoff, 5, 2)

// The wire format is in pkg/skychat/message. Frames are length prefixed because skynet can
// split one Write, and writes are mutexed so frames never interleave.
var (
	addr     string
	portless bool
	appCl    *app.Client
	appLog   func(format string, args ...any) // App logger function
	// chatLog is the logger to use everywhere, because appCl is nil in --standalone and calling
	// appCl.Log() there would panic.
	chatLog   logging.FieldLogger
	hub       *sseHub        // SSE broadcast registry; see sse.go-like helpers below
	chatCtrl  *dm.Controller // shared 1:1 DM core (pkg/skychat/dm): conns, read loop, envelopes, send
	appPort   uint16
	useSkynet bool
	useDmsg   bool

	// standalone skips the visor app-launcher handshake. Skynet and dmsg become no-ops, while
	// TCP-direct and HTTP still work and survive visor restarts.
	standalone bool

	// passwordFile holds the password hash for basic auth on every HTTP endpoint (see auth.go).
	// Empty or unset means no auth.
	passwordFile  string
	internalToken string

	// Persistence (Phase 1) — all off by default.
	persistEnabled       bool
	persistDBPath        string
	persistMaxMsgSize    int
	persistPerPeerRate   int
	persistPerPeerCap    int
	persistTotalCapMB    int
	persistTTLDays       int
	persistWhitelistFile string
	persistSeedCount     int

	// historyStore keeps the chat history: on disk with --persist, else in
	// memory for the life of the process. historyOnDisk says which.
	historyStore  history.Store
	historyOnDisk bool

	// counterMu guards the SSE-hub drop counter and is never held across I/O. DM counters live in
	// dm.Controller (chatCtrl.Stats()).
	counterMu sync.Mutex
	startedAt = time.Now()

	// sseDropCount counts messages the SSE hub dropped on a full subscriber buffer, shown in
	// /status.
	sseDropCount uint64
)

// frameProtoVersion is the wire protocol version, shown in /status to spot skew. Bump it on
// any frame-layout change.
const frameProtoVersion = 1

// schemaVersion is the listen-output JSON schema version on banner events. Bump it on breaking
// changes to event fields, not on additive ones.
const schemaVersion = "v1"

// newEventID returns a random 64-bit hex id for SSE events, used for correlation, dedup and
// acks.
func newEventID() string {
	var buf [8]byte
	_, _ = cryptoRand.Read(buf[:]) //nolint:errcheck
	return fmt.Sprintf("%016x", binary.BigEndian.Uint64(buf[:]))
}

// sseSubscriberBufSize is the per-client buffer. A slow client drops messages without blocking
// the producer and recovers them from replay.
const sseSubscriberBufSize = 64

// sseReplayBufSize is the replay ring depth, enough for a few minutes of chat, so a briefly
// disconnected listener misses nothing.
const sseReplayBufSize = 256

// sseHub broadcasts each message to every SSE client and keeps a ring of the last
// sseReplayBufSize messages for new subscribers.
type sseHub struct {
	mu      sync.Mutex
	clients map[chan string]struct{}

	// Ring buffer for replay. `head` is the next write slot; `count`
	// is how many slots are populated (saturates at len(replay)).
	replay     []string
	replayHead int
	replayLen  int

	// The /events stream, with a monotonic seq, a ring of eventRingSize and ?since= resume. It is
	// separate from the legacy replay so /sse stays byte-for-byte unchanged.
	seq        uint64
	events     []chatEvent
	eventsHead int
	eventsLen  int
	eventSubs  map[*eventSub]struct{}
}

// chatEvent is the structured chat event streamed as NDJSON by GET /events.
type chatEvent struct {
	Seq       uint64    `json:"seq"`
	ID        string    `json:"id"`
	TS        time.Time `json:"ts"`
	Channel   string    `json:"channel"`   // dm|group|pair|system
	Transport string    `json:"transport"` // skynet|dmsg|cxo|tcp-direct
	Dir       string    `json:"dir"`       // in|out
	From      string    `json:"from,omitempty"`
	To        string    `json:"to,omitempty"`
	GroupID   string    `json:"group_id,omitempty"`
	Text      string    `json:"text"`
	ReplyToID string    `json:"reply_to_id,omitempty"`
	Len       int       `json:"len"`

	// File fields, set only on file events. FilePath is the receiver's local path on "in" events,
	// and FileStatus is "sent", "received" or "failed".
	FileID     string `json:"file_id,omitempty"`
	FileName   string `json:"file_name,omitempty"`
	FileSize   int64  `json:"file_size,omitempty"`
	FilePath   string `json:"file_path,omitempty"`
	FileStatus string `json:"file_status,omitempty"`
	// FileLimit is the size limit in bytes a "refused-size" file was over.
	FileLimit int64 `json:"file_limit,omitempty"`

	// Request marks an inbound message from a peer not yet let in, while
	// approval is on (see privacy.go). The UI lists it under Requests.
	Request bool `json:"request,omitempty"`
}

// eventSub is a /events subscriber: a buffered channel plus the set of
// channels it wants (nil = the default dm+group+pair set).
type eventSub struct {
	ch       chan chatEvent
	channels map[string]bool
}

const (
	// eventRingSize bounds the structured-event replay ring.
	eventRingSize = 10000
	// eventTTL bounds replay age — events older than this are not replayed
	// even if still in the ring (the 24h window from the agreed design).
	eventTTL = 24 * time.Hour
	// eventSubBufSize is the per-/events-client buffer depth.
	eventSubBufSize = 256
)

// Channel taxonomy.
const (
	channelDM     = "dm"
	channelGroup  = "group"
	channelPair   = "pair"
	channelSystem = "system"
)

// defaultEventChannels is what `--channel all` (or no filter) resolves to:
// dm+group+pair. "system" is opt-in only.
func defaultEventChannels() map[string]bool {
	return map[string]bool{channelDM: true, channelGroup: true, channelPair: true}
}

func newSSEHub() *sseHub {
	return &sseHub{
		clients:   make(map[chan string]struct{}),
		replay:    make([]string, sseReplayBufSize),
		events:    make([]chatEvent, eventRingSize),
		eventSubs: make(map[*eventSub]struct{}),
	}
}

// subscribe returns a buffered client channel, pre-filled from the replay ring, and an
// unsubscribe func the caller must call.
func (h *sseHub) subscribe() (<-chan string, func()) {
	ch := make(chan string, sseSubscriberBufSize)
	h.mu.Lock()
	// Drain replay oldest first without blocking. Overflow beyond the buffer is dropped.
	if h.replayLen > 0 {
		start := (h.replayHead - h.replayLen + len(h.replay)) % len(h.replay)
	replayLoop:
		for i := 0; i < h.replayLen; i++ {
			idx := (start + i) % len(h.replay)
			select {
			case ch <- h.replay[idx]:
			default:
				break replayLoop
			}
		}
	}
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.clients[ch]; ok {
			delete(h.clients, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// forgetPeer drops the 1:1 conversation with pk (DM and pair) from both rings, or the next
// page load would replay and recreate it. Group posts stay.
func (h *sseHub) forgetPeer(pk string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.replayLen > 0 {
		kept := make([]string, 0, h.replayLen)
		start := (h.replayHead - h.replayLen + len(h.replay)) % len(h.replay)
		for i := 0; i < h.replayLen; i++ {
			entry := h.replay[(start+i)%len(h.replay)]
			if !legacySSENamesPeer(entry, pk) {
				kept = append(kept, entry)
			}
		}
		h.replay = make([]string, len(h.replay))
		copy(h.replay, kept)
		h.replayLen = len(kept)
		h.replayHead = len(kept) % len(h.replay)
	}

	if h.eventsLen > 0 {
		kept := make([]chatEvent, 0, h.eventsLen)
		start := (h.eventsHead - h.eventsLen + len(h.events)) % len(h.events)
		for i := 0; i < h.eventsLen; i++ {
			ev := h.events[(start+i)%len(h.events)]
			if (ev.Channel == channelDM || ev.Channel == channelPair) && (ev.From == pk || ev.To == pk) {
				continue
			}
			kept = append(kept, ev)
		}
		h.events = make([]chatEvent, len(h.events))
		copy(h.events, kept)
		h.eventsLen = len(kept)
		h.eventsHead = len(kept) % len(h.events)
	}
}

// forgetMessage drops one message of the 1:1 conversation with pk from both
// replay rings, so a page that loads after a delete is not handed it back.
func (h *sseHub) forgetMessage(pk, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.replayLen > 0 {
		kept := make([]string, 0, h.replayLen)
		start := (h.replayHead - h.replayLen + len(h.replay)) % len(h.replay)
		for i := 0; i < h.replayLen; i++ {
			entry := h.replay[(start+i)%len(h.replay)]
			if !legacySSENamesPeer(entry, pk) || !legacySSENamesMessage(entry, id) {
				kept = append(kept, entry)
			}
		}
		h.replay = make([]string, len(h.replay))
		copy(h.replay, kept)
		h.replayLen = len(kept)
		h.replayHead = len(kept) % len(h.replay)
	}

	if h.eventsLen > 0 {
		kept := make([]chatEvent, 0, h.eventsLen)
		start := (h.eventsHead - h.eventsLen + len(h.events)) % len(h.events)
		for i := 0; i < h.eventsLen; i++ {
			ev := h.events[(start+i)%len(h.events)]
			if (ev.Channel == channelDM || ev.Channel == channelPair) && (ev.From == pk || ev.To == pk) &&
				(ev.ID == id || ev.FileID == id) {
				continue
			}
			kept = append(kept, ev)
		}
		h.events = make([]chatEvent, len(h.events))
		copy(h.events, kept)
		h.eventsLen = len(kept)
		h.eventsHead = len(kept) % len(h.events)
	}
}

// legacySSENamesMessage reports whether a legacy /sse entry is the message id:
// its own id, or for a file the transfer id.
func legacySSENamesMessage(entry, id string) bool {
	var m map[string]any
	if err := json.Unmarshal([]byte(entry), &m); err != nil {
		return false
	}
	msgID, _ := m["id"].(string)
	fileID, _ := m["file_id"].(string)
	return msgID == id || fileID == id
}

// legacySSENamesPeer reports whether a legacy /sse entry is a DM or "pair" message of the 1:1
// conversation with pk. Group and status entries stay.
func legacySSENamesPeer(entry, pk string) bool {
	var m map[string]any
	if err := json.Unmarshal([]byte(entry), &m); err != nil {
		return false
	}
	switch ch, _ := m["channel"].(string); ch {
	case channelDM, channelPair, "":
	default:
		return false
	}
	sender, _ := m["sender"].(string)
	to, _ := m["to"].(string)
	return sender == pk || to == pk
}

// clientCount returns how many SSE subscribers are currently
// connected. Used by /status for operator health probes.
func (h *sseHub) clientCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// broadcast sends msg to every client, dropping to full buffers, and records it for replay.
// With no subscribers it also ticks sseDropCount.
func (h *sseHub) broadcast(msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Always record in the replay ring, regardless of live-subscriber
	// state. The ring overwrites oldest-first when full.
	h.replay[h.replayHead] = msg
	h.replayHead = (h.replayHead + 1) % len(h.replay)
	if h.replayLen < len(h.replay) {
		h.replayLen++
	}

	h.fanout(msg)
}

// broadcastLive sends only to current subscribers, for alerts whose state an endpoint serves,
// so replay cannot toast them again. Chat messages must use broadcast.
func (h *sseHub) broadcastLive(msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fanout(msg)
}

// fanout delivers msg to every live subscriber and counts what could not
// be delivered. Caller holds h.mu.
func (h *sseHub) fanout(msg string) {
	var drops uint64
	if len(h.clients) == 0 {
		// Count the gap with no subscribers for /status. A broadcastLive message is simply lost.
		drops = 1
	} else {
		for ch := range h.clients {
			select {
			case ch <- msg:
			default:
				drops++
			}
		}
	}
	if drops > 0 {
		counterMu.Lock()
		sseDropCount += drops
		counterMu.Unlock()
	}
}

// recordEvent assigns seq and time, stores the event and fans it to /events subscribers. It
// does not touch /sse, for which see publishEvent.
func (h *sseHub) recordEvent(ev chatEvent) {
	if ev.Len == 0 {
		ev.Len = len(ev.Text)
	}
	if ev.Channel == "" {
		ev.Channel = channelDM
	}

	// Every chat surface passes here, so count inbound messages for the unread estimate here.
	if ev.Dir == "in" {
		noteInboundForUnread()
	}

	h.mu.Lock()
	h.seq++
	ev.Seq = h.seq
	if ev.TS.IsZero() {
		ev.TS = time.Now().UTC()
	}
	h.events[h.eventsHead] = ev
	h.eventsHead = (h.eventsHead + 1) % len(h.events)
	if h.eventsLen < len(h.events) {
		h.eventsLen++
	}
	for sub := range h.eventSubs {
		if !sub.channels[ev.Channel] {
			continue
		}
		select {
		case sub.ch <- ev:
		default: // slow consumer — recoverable via ?since= on reconnect
		}
	}
	h.mu.Unlock()
}

// publishEvent records a chat message for /events and renders it to /sse. Pairing instead uses
// recordEvent with its own broadcast.
func (h *sseHub) publishEvent(ev chatEvent) {
	if ev.Len == 0 {
		ev.Len = len(ev.Text)
	}
	if ev.Channel == "" {
		ev.Channel = channelDM
	}
	h.recordEvent(ev)
	h.broadcast(renderLegacySSE(ev))
}

// renderLegacySSE renders the historical /sse JSON. file_* fields are only added, so line
// consumers such as `cli skychat listen` ignore them.
func renderLegacySSE(ev chatEvent) string {
	m := map[string]any{
		"sender":  ev.From,
		"message": ev.Text,
		"network": ev.Transport,
		"dir":     ev.Dir,
		"id":      ev.ID,
		"len":     ev.Len,
	}
	if ev.To != "" {
		m["to"] = ev.To
	}
	// Unwrap a skychat_reply body into plain text and reply_to_* fields.
	if meta, ok := parseReplyText(ev.Text); ok {
		m["message"] = meta.Text
		enrichReplyRow(m, meta)
	} else if fmeta, ok := parseForwardText(ev.Text); ok {
		// Unwrap a forward too. A body carries at most one envelope.
		m["message"] = fmeta.Text
		enrichForwardRow(m, fmeta)
	}
	if ev.ReplyToID != "" {
		// reply_to_id lets the bundled SPA, which reads /sse, thread replies by message id.
		m["reply_to_id"] = ev.ReplyToID
	}
	if ev.Request {
		m["request"] = true
	}
	if ev.FileID != "" {
		m["file_id"] = ev.FileID
		m["file_name"] = ev.FileName
		m["file_size"] = ev.FileSize
		m["file_status"] = ev.FileStatus
		// A saved local path becomes the /files/<name> URL.
		if ev.FilePath != "" {
			m["file_url"] = "/files/" + filepath.Base(ev.FilePath)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// subscribeEvents subscribes to channels (nil means dm+group+pair), replaying events after
// since within eventTTL. The caller must call the unsubscribe func.
func (h *sseHub) subscribeEvents(channels map[string]bool, since uint64) (<-chan chatEvent, func()) {
	// Resolve nil ("default") to the dm+group+pair set so system stays opt-in
	// and the fan-out/replay filters can assume a concrete set.
	if channels == nil {
		channels = defaultEventChannels()
	}
	h.mu.Lock()
	var replay []chatEvent
	if h.eventsLen > 0 {
		start := (h.eventsHead - h.eventsLen + len(h.events)) % len(h.events)
		for i := 0; i < h.eventsLen; i++ {
			ev := h.events[(start+i)%len(h.events)]
			if ev.Seq <= since {
				continue
			}
			if !channels[ev.Channel] {
				continue
			}
			if time.Since(ev.TS) > eventTTL {
				continue
			}
			replay = append(replay, ev)
		}
	}
	// Room for the whole replay. An event left out of it would never be asked
	// for, since the next live one moves the client's cursor past it.
	sub := &eventSub{ch: make(chan chatEvent, eventSubBufSize+len(replay)), channels: channels}
	for _, ev := range replay {
		sub.ch <- ev
	}
	h.eventSubs[sub] = struct{}{}
	h.mu.Unlock()
	return sub.ch, func() {
		h.mu.Lock()
		if _, ok := h.eventSubs[sub]; ok {
			delete(h.eventSubs, sub)
			close(sub.ch)
		}
		h.mu.Unlock()
	}
}

// parseEventChannels turns a comma-separated list into a set. Empty or "all" alone returns nil
// for the default, and unknown tokens are ignored.
func parseEventChannels(csv string) map[string]bool {
	csv = strings.TrimSpace(csv)
	if csv == "" {
		return nil
	}
	set := make(map[string]bool)
	onlyAll := true
	for tok := range strings.SplitSeq(csv, ",") {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "", "all":
			for c := range defaultEventChannels() {
				set[c] = true
			}
		case channelDM:
			set[channelDM] = true
			onlyAll = false
		case channelGroup:
			set[channelGroup] = true
			onlyAll = false
		case channelPair:
			set[channelPair] = true
			onlyAll = false
		case channelSystem:
			set[channelSystem] = true
			onlyAll = false
		}
	}
	if len(set) == 0 || onlyAll {
		return nil // pure default
	}
	return set
}

func init() {
	launcher.RegisterApp("skychat", RunSkychat)
	launcher.RegisterAppFlags("skychat", RootCmd.Flags())
	RootCmd.Flags().StringVar(&addr, "addr", skyenv.SkychatAddr, "address to bind. \":PORT\" binds localhost only; use \"*:PORT\" or \"0.0.0.0:PORT\" for all interfaces")
	RootCmd.Flags().BoolVar(&portless, "portless", false, "don't bind a TCP port; reach the UI only through the visor's control surface (the in-process surface is published either way)")
	RootCmd.Flags().Uint16Var(&appPort, "port", 0, "routing port for communication between app and visor")
	RootCmd.Flags().BoolVar(&useSkynet, "skynet", true, "listen on skynet network")
	RootCmd.Flags().BoolVar(&useDmsg, "dmsg", true, "listen on dmsg network")
	RootCmd.Flags().BoolVar(&osNotify, "os-notify", true, "post host-OS desktop notifications for inbound messages when no browser UI is showing them (no-ops on a headless host)")
	RootCmd.Flags().StringVar(&passwordFile, "password-file", "", "file with a line <hex salt>:<hex SHA-256 of password and salt>; when set, the HTTP endpoints need that password (basic auth)")
	RootCmd.Flags().StringVar(&internalToken, "internal-token", "", "shared secret used by the hypervisor's reverse proxy to bypass the password gate; managed automatically by the visor")

	// Persistence flags (Phase 1). All default off; when --persist is set,
	// the others fall back to conservative defaults.
	RootCmd.Flags().BoolVar(&persistEnabled, "persist", false, "persist chat history to a local BoltDB (off by default)")
	RootCmd.Flags().StringVar(&persistDBPath, "persist-db", "", "path to the BoltDB file (default: <work-dir>/skychat-history.db)")
	RootCmd.Flags().IntVar(&persistMaxMsgSize, "persist-max-size", 4096, "maximum persisted message size in bytes")
	RootCmd.Flags().IntVar(&persistPerPeerRate, "persist-per-peer-rate", 20, "persisted messages per minute per peer (rate limit)")
	RootCmd.Flags().IntVar(&persistPerPeerCap, "persist-per-peer-cap", 500, "maximum persisted messages per peer (FIFO eviction)")
	RootCmd.Flags().IntVar(&persistTotalCapMB, "persist-total-cap", 10, "total persisted storage cap in MB")
	RootCmd.Flags().IntVar(&persistTTLDays, "persist-ttl", 30, "days to keep persisted messages before sweep (0 disables)")
	RootCmd.Flags().StringVar(&persistWhitelistFile, "persist-whitelist", "", "path to file with one peer PK per line; if set, only these peers are persisted")
	RootCmd.Flags().IntVar(&persistSeedCount, "persist-seed", 50, "number of recent messages to seed new SSE clients with (0 disables)")
	fileLimitFlagsAdd(RootCmd.Flags())

	// Pairing is off by default so the legacy plain-text DM path used by e2e tests is unaffected.
	RootCmd.Flags().BoolVar(&pairEnable, "pair-enable", false, "enable per-partner CXO pair feeds (HTTP /pair endpoints + handshake)")
	RootCmd.Flags().StringVar(&pairRPCAddr, "pair-rpc", "localhost:3435", "visor RPC address used by the pair manager")
	RootCmd.Flags().DurationVar(&pairPollInterval, "pair-poll-interval", time.Second, "how often skychat drains the visor's pair-message inbox onto the SSE stream")

	// TCP-direct entry points — see tcp_direct.go. Defaults disabled.
	RootCmd.Flags().StringVar(&tcpListen, "tcp-listen", "", "accept noise-XK on TCP (e.g. ':8800'); needs an identity (--sk/-c/env). --tcp-whitelist optional (empty = open to any authenticated key). Bidirectional once established.")
	RootCmd.Flags().StringSliceVar(&tcpPeers, "tcp-peer", nil, "persistent outbound TCP-direct peer: tcp://<pk>@host:port (repeat for many). For NAT-side hosts that dial out to public-IP peers.")
	RootCmd.Flags().StringVar(&tcpWhitelist, "tcp-whitelist", "", "comma-separated peer PKs allowed to connect via --tcp-listen (empty = open to any authenticated key, matching skynet/CXO convention)")
	RootCmd.Flags().StringVar(&tcpSKFlag, "sk", "", "identity SK for TCP-direct (hex). Overrides env + config.")
	RootCmd.Flags().StringVarP(&tcpConfigPath, "config", "c", "", "path to skywire.json — only the sk field is read, for TCP-direct / CXO identity")
	RootCmd.Flags().BoolVar(&cxoEnable, "cxo", false, "enable CXO-backed messaging over native TCP (no dmsg): publish outbound to your CXO feed, subscribe to --cxo-peer feeds. Works in --standalone.")
	RootCmd.Flags().StringVar(&cxoListen, "cxo-listen", ":8802", "CXO-TCP listen address for your feed (peers dial this)")
	RootCmd.Flags().StringSliceVar(&cxoPeers, "cxo-peer", nil, "subscribe to a peer's CXO feed: tcp://<feedpk>@host:port (repeat for many)")
	RootCmd.Flags().StringVar(&cxoGroup, "cxo-group", "", "enable federated CXO GROUP chat with this group id (over native TCP, roster/signing/gossip); members from --cxo-peer, owner from --cxo-group-owner")
	RootCmd.Flags().StringVar(&cxoGroupOwner, "cxo-group-owner", "", "group owner PK (your role is owner if it equals your identity, else member)")
	RootCmd.Flags().StringVar(&cxoGroupName, "cxo-group-name", "", "name the web page shows for the --cxo-group (default: the group id)")
	RootCmd.Flags().BoolVar(&standalone, "standalone", false, "run without a parent visor: skip PROC_CONFIG handshake, disable skynet/dmsg listenLoops, keep --tcp-listen/--tcp-peer + the HTTP control surface. Pair-RPC endpoints become 503 (no visor pair-rpc to relay through). Use this to run a long-lived chat-app that survives visor restarts — reachable via TCP-direct only.")
}

// RootCmd is the root command for skywire-cli
var RootCmd = &cobra.Command{
	Use:                   "skychat",
	Short:                 "skywire chat application",
	Long:                  calvin.AsciiFont("skychat"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(_ *cobra.Command, args []string) {
		ctx := context.Background()

		if err := RunSkychat(ctx, args); err != nil {
			cmdutil.Fatal(err)
		}
	},
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}

// RunSkychat runs the skychat app logic. This can be called from the visor or from the CLI.
func RunSkychat(ctx context.Context, args []string) error {
	// Parse flags when called via internal launcher
	if len(args) > 0 {
		// Create independent FlagSet for parsing without initialization cycle
		fs := pflag.NewFlagSet("skychat", pflag.ContinueOnError)
		fs.StringVar(&addr, "addr", skyenv.SkychatAddr, "address to bind")
		fs.BoolVar(&portless, "portless", false, "no TCP port; reach the UI only through the visor's control surface")
		fs.Uint16Var(&appPort, "port", 0, "routing port")
		fs.BoolVar(&useSkynet, "skynet", true, "listen on skynet")
		fs.BoolVar(&useDmsg, "dmsg", true, "listen on dmsg")
		fs.BoolVar(&osNotify, "os-notify", true, "host-OS desktop notifications when no UI is attached")
		fs.StringVar(&passwordFile, "password-file", "", "password hash file for HTTP basic auth")
		fs.StringVar(&internalToken, "internal-token", "", "hypervisor proxy bypass token")
		fs.BoolVar(&persistEnabled, "persist", false, "persist chat history to BoltDB")
		fs.StringVar(&persistDBPath, "persist-db", "", "path to BoltDB file")
		fs.IntVar(&persistMaxMsgSize, "persist-max-size", 4096, "max message size bytes")
		fs.IntVar(&persistPerPeerRate, "persist-per-peer-rate", 20, "per-peer rate limit / min")
		fs.IntVar(&persistPerPeerCap, "persist-per-peer-cap", 500, "per-peer message cap")
		fs.IntVar(&persistTotalCapMB, "persist-total-cap", 10, "total storage cap in MB")
		fs.IntVar(&persistTTLDays, "persist-ttl", 30, "days to keep persisted messages")
		fs.StringVar(&persistWhitelistFile, "persist-whitelist", "", "whitelist file path")
		fs.IntVar(&persistSeedCount, "persist-seed", 50, "messages to seed SSE clients with")
		fileLimitFlagsAdd(fs)
		fs.BoolVar(&pairEnable, "pair-enable", false, "enable per-partner CXO pair feeds")
		fs.StringVar(&pairRPCAddr, "pair-rpc", "localhost:3435", "visor RPC address for pair manager")
		fs.DurationVar(&pairPollInterval, "pair-poll-interval", time.Second, "pair inbox poll interval")
		// TCP-direct flags must be parseable in the visor-launched
		// path too — visor passes args verbatim from skywire.json.
		fs.StringVar(&tcpListen, "tcp-listen", "", "TCP-direct listen addr")
		fs.StringSliceVar(&tcpPeers, "tcp-peer", nil, "tcp://<pk>@host:port (repeatable)")
		fs.StringVar(&tcpWhitelist, "tcp-whitelist", "", "comma-separated allowed peer PKs")
		fs.StringVar(&tcpSKFlag, "sk", "", "TCP-direct identity SK (hex)")
		fs.StringVarP(&tcpConfigPath, "config", "c", "", "skywire.json path for SK")
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("failed to parse flags: %w", err)
		}
	}

	// Wrap context with cancel to allow graceful shutdown
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if standalone {
		// Standalone has no app-launcher, so force skynet and dmsg off to avoid a nil rpcC.
		useSkynet = false
		useDmsg = false
		standaloneLog := logging.New()
		standaloneLog.SetOutput(cmdutil.Stderr())
		standaloneLog.SetFormatter(&logging.TextFormatter{
			FullTimestamp:      true,
			AlwaysQuoteStrings: true,
			QuoteEmptyFields:   true,
			ForceFormatting:    true,
			DisableColors:      false,
			ForceColors:        true,
			TimestampFormat:    "2006-01-02T15:04:05.0000Z07:00",
		})
		chatLog = standaloneLog.WithField("_module", "skychat-standalone")
		appLog = func(format string, args ...any) {
			chatLog.Infof(format, args...)
		}
	} else {
		appCl = app.NewClient(nil)
		defer appCl.Close()
		chatLog = appCl.Log()
		appLog = func(format string, args ...any) {
			appCl.Log().Infof(format, args...)
		}
	}

	appLog("Build info: %s", buildinfo.Version())
	if standalone {
		appLog("Successfully started skychat in --standalone mode (no visor handshake; TCP-direct + HTTP control surface only).")
	} else {
		appLog("Successfully started skychat.")
	}

	// Open the address book even with history off, so names still show.
	openContactStore(contactStorePath())
	openPrivacyStore(privacyStorePath())
	openMuteStore(muteStorePath())
	groupDelivered = groupDeliveryLogOpen(groupDeliveryLogPath())
	openPinStore(pinStorePath())
	openDeleteOutbox(deleteOutboxPath())
	pendingInvitesOpen(identityStatePath(stateDir(), identityScope(), "skychat-pair-invites.json"))

	if persistEnabled {
		if err := openHistoryStore(); err != nil {
			appLog("Failed to open history store: %v — keeping history in memory only", err)
		} else {
			historyOnDisk = true
		}
	}
	if historyStore == nil {
		historyStore = openMemoryHistory()
	}
	defer func() {
		if historyStore != nil {
			if err := historyStore.Close(); err != nil {
				appLog("history store close: %v", err)
			}
		}
	}()

	hub = newSSEHub()

	// Standalone has no assigned port, so this placeholder is only for logs.
	var port routing.Port
	if appCl != nil {
		port = appCl.Config().RoutingPort
		if appPort != 0 {
			port = routing.Port(appPort)
			appCl.SetAppPortOrLog(port)
		}
	} else if appPort != 0 {
		port = routing.Port(appPort)
	}

	// The DM path is the shared dm.Controller, also used by the wasm visor. In --standalone it is
	// not Started, but TCP-direct conns can still be Served into it.
	var nets []appnet.Type
	if useSkynet {
		nets = append(nets, appnet.TypeSkynet)
	}
	if useDmsg {
		nets = append(nets, appnet.TypeDmsg)
	}
	var dmClient dm.Client
	if appCl != nil {
		dmClient = appCl
	}
	// A message no network delivers is parked on the contact's dmsg-async
	// inbox through the visor, which also fetches what waits for this one.
	var parker dm.Parker
	if appCl != nil && !standalone {
		parker = appChatParker{appCl}
	}
	chatCtrl = dm.New(dm.Config{
		Client:    dmClient,
		Store:     historyStore,
		Networks:  nets,
		Port:      port,
		OnEvent:   onChatEvent,
		DialRetry: func(dctx context.Context, fn func() error) error { return r.Do(dctx, fn) },
		PreHandleFrame: func(peer cipher.PubKey, payload []byte) bool {
			// A blocked peer's frames are dropped before anything else sees
			// them: nothing is stored, shown or acknowledged.
			if inboundVerdict(peer.Hex()) == privacy.Reject {
				return true
			}
			// Pair-control and file-request envelopes are consumed here and never shown as chat.
			if handlePairControlFrame(context.Background(), peer, payload) {
				return true
			}
			return handleFileRequestFrame(context.Background(), peer, payload) || handleFileOfferFrame(peer, payload)
		},
		// A receipt about a message WE sent becomes a dm-status event, which is
		// how the browser advances a bubble's tick to received / read.
		OnReceipt: func(peer, id, kind string) {
			switch kind {
			case message.TypeAck:
				if target, ok := dm.DeletedID(id); ok {
					deletes.acked(peer, target)
					return
				}
				broadcastDMStatus(id, dmStatusReceived, peer)
			case message.TypeRead:
				broadcastDMStatus(id, dmStatusRead, peer)
			}
		},
		// The peer deleted a message for everyone. Prune the store too, or a hidden message would come
		// back from /history.
		OnDelete: func(peer, id string) {
			forgetPersisted(peer, id)
			broadcastDMStatus(id, dmStatusDeleted, peer)
		},
		StaleAckWindow: staleAckWindow,
		Parker:         parker,
		Log:            func(f string, a ...any) { appLog(f, a...) },
	})
	if len(nets) > 0 && !standalone && appCl != nil {
		if err := chatCtrl.Start(ctx); err != nil {
			appLog("skychat: dm controller start: %v", err)
		}
		go chatCtrl.RunParked(ctx)
	}
	// TCP-direct is opt-in via --tcp-listen and --tcp-peer, see tcp_direct.go.
	if err := startTCPDirect(ctx); err != nil {
		appLog("skychat: tcp-direct startup failed: %v — continuing with dmsg/skynet only", err)
	}
	// CXO-backed messaging entry point (native TCP, no dmsg). Opt-in via
	// --cxo; nil-effect when unset. See cxo_tcp.go.
	if err := startCXOTCP(ctx); err != nil {
		appLog("skychat: cxo startup failed: %v — continuing without CXO mode", err)
	}
	// File transfer listens on skyenv.SkychatFilePort, and does nothing if appCl is nil.
	startFileXfer(ctx)
	if !useSkynet && !useDmsg && tcpListen == "" && len(tcpPeers) == 0 && !cxoEnable && cxoGroup == "" {
		appLog("Warning: no network types enabled, skychat will not accept connections")
	}

	if runtime.GOOS == "windows" {
		ipcClient, err := ipc.StartClient(skyenv.SkychatName, nil)
		if err != nil {
			appLog("Error creating ipc server for skychat client: %v", err)
			appCl.SetErrorOrLog(err)
			return err
		}
		go handleIPCSignal(ipcClient)
	}

	connectPairRPC()
	startPairRPCWatchdog(ctx)
	startVoiceMissedWatcher(ctx)
	defer stopVoiceMissedWatcher()
	defer stopPairRPCWatchdog()
	startPairPoller(ctx)
	defer stopPairPoller()
	startGroupPoller(ctx)
	startDeleteRetries(ctx)
	defer stopGroupPoller()

	// Wire optional password protection. If passwordFile is empty or
	// the file is missing, requireAuth* are no-ops.
	if err := loadSkychatPassword(passwordFile); err != nil {
		appLog("password file load: %v — refusing requests until the password is set again", err)
	}
	setSkychatInternalToken(internalToken)

	// Use a fresh ServeMux, because re-registering on DefaultServeMux panics when RunSkychat runs
	// twice in one process.
	mux := http.NewServeMux()
	logOSNotifyStartup()
	mux.HandleFunc("/message", requireAuthFunc(waitsOnPeer(messageHandler(ctx))))
	mux.HandleFunc("/link", requireAuthFunc(linkHandler()))
	mux.HandleFunc("/sse", requireAuthFunc(sseHandler))
	mux.HandleFunc("/events", requireAuthFunc(eventsHandler))
	mux.HandleFunc("/history", requireAuthFunc(historyHandler))
	mux.HandleFunc("/history/peers", requireAuthFunc(historyPeersHandler))
	mux.HandleFunc("/history/forget", requireAuthFunc(forgetHandler))
	mux.HandleFunc("/search", requireAuthFunc(searchHandler))
	mux.HandleFunc("/status", requireAuthFunc(statusHandler))
	mux.HandleFunc("/unread", requireAuthFunc(unreadHandler))
	mux.HandleFunc("/send-file", requireAuthFunc(sendFileHandler(ctx)))
	mux.HandleFunc("/files/", requireAuthFunc(downloadFileHandler))
	mux.HandleFunc("/thumb/", requireAuthFunc(thumbnailHandler))
	mux.HandleFunc("/request-file", requireAuthFunc(waitsOnPeer(requestFileHandler(ctx))))
	mux.HandleFunc("/read-receipt", requireAuthFunc(readReceiptHandler(ctx)))
	mux.HandleFunc("/delete", requireAuthFunc(waitsOnPeer(deleteHandler(ctx))))
	mux.HandleFunc("/notify-capable", requireAuthFunc(notifyCapableHandler))
	mux.HandleFunc("/notify-focus", requireAuthFunc(notifyFocusHandler))
	registerPairHTTPHandlers(ctx, mux)
	registerGroupHTTPHandlers(mux)
	registerProfileHTTPHandlers(mux)
	registerVoiceHTTPHandlers(mux)
	registerCallLogHandler(mux)
	registerContactHandlers(mux)
	registerPrivacyHandlers(mux)
	mux.HandleFunc("/notify-settings", requireAuthFunc(notifySettingsHandler))
	mux.HandleFunc("/pins", requireAuthFunc(pinsHandler))
	registerTransferHandlers(mux)
	registerPresenceHTTPHandlers(mux)
	registerPageHandlers(mux)
	startPresenceLoop(ctx)

	// Register the mux for the hypervisor's in-process proxy, even with a TCP port, to avoid its
	// write deadline. The clear on exit is identity-checked so a restart is safe.
	handler := handlerUntil(ctx, mux)
	launcher.RegisterHTTPHandler(skyenv.SkychatName, handler)
	defer launcher.ClearHTTPHandler(skyenv.SkychatName, handler)

	// Portless mode opens no TCP port, so the registration above is the only way in.
	if portless {
		appLog("Serving skychat in-process (portless) via the visor control surface")
		appCl.SetStatusOrLog(appserver.AppDetailedStatusRunning)
		<-ctx.Done()
		appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
		return nil
	}

	url := ""
	address := addr
	if len(address) >= 2 && address[:2] == "*:" {
		url = "0.0.0.0" + address[1:]
	} else if len(address) >= 1 && address[:1] == ":" {
		// Unlike Go's own ":PORT", this stays on localhost so an old config
		// holding "--addr :8001" never puts the chat UI on the LAN.
		url = "127.0.0.1" + address
		appLog("--addr %s binds localhost only; use *%s or 0.0.0.0%s to serve other machines", address, address, address)
	} else if host, port, err := net.SplitHostPort(address); err == nil && host != "" && port != "" {
		url = address
	} else {
		url = "127.0.0.1:8001"
	}

	appLog("Serving HTTP on %s", url)

	if runtime.GOOS != "windows" {
		termCh := make(chan os.Signal, 1)
		signal.Notify(termCh, os.Interrupt)

		go func() {
			select {
			case <-termCh:
				appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
				cancel()
			case <-ctx.Done():
				appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
				return
			}
		}()
	}

	appCl.SetStatusOrLog(appserver.AppDetailedStatusRunning)
	srv := &http.Server{
		Addr:    url,
		Handler: handler,
		// ReadHeaderTimeout only guards headers against slowloris. A body timeout would truncate large
		// uploads.
		ReadHeaderTimeout: 5 * time.Second,
		// The SSE and /send-file handlers clear their own write deadline.
		WriteTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil {
			// A port that will not bind costs only the local UI. Keep running, as the mesh listeners and
			// the hypervisor's chat tab still work.
			appLog("HTTP server error on %s: %v — continuing without the local "+
				"UI port; reach skychat through the hypervisor, or set a free "+
				"address with --addr", url, err)
			<-ctx.Done()
			appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
			return nil
		}
	case <-ctx.Done():
		appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			_ = srv.Close() //nolint:errcheck
		}
	}

	return nil
}

// handlerUntil ends the requests of next when ctx ends. The event streams run as
// long as their page is open, and would keep a stopped app alive.
func handlerUntil(ctx context.Context, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()
		next.ServeHTTP(w, r.WithContext(rctx))
	})
}

func messageHandler(ctx context.Context) func(w http.ResponseWriter, rreq *http.Request) {
	return func(w http.ResponseWriter, req *http.Request) {

		var data struct {
			Recipient string `json:"recipient"`
			Message   string `json:"message"`
			Network   string `json:"network,omitempty"`
			// WaitMS, if positive, blocks up to that long (clamped) for the peer's chat-ack, returning 200
			// when acked and 504 on timeout.
			WaitMS int `json:"wait_ms,omitempty"`
			// Receipts wraps the message with an id and returns at once, and received and read arrive
			// later as dm-status events. The CLI's plain send stays unchanged.
			Receipts bool `json:"receipts,omitempty"`
			// ReplyTo is the id of a quoted message. It forces a chat-msg envelope so the recipient sees
			// the thread.
			ReplyTo string `json:"reply_to,omitempty"`
		}
		if err := json.NewDecoder(req.Body).Decode(&data); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		pk := cipher.PubKey{}
		if err := pk.UnmarshalText([]byte(data.Recipient)); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		if data.Network == noteNetwork {
			noteWrite(w, pagePK(), pk, data.Message, data.ReplyTo)
			return
		}

		// Determine network type - default to skynet, allow dmsg or auto.
		netType := appnet.TypeSkynet
		autoNet := false
		if data.Network != "" {
			switch data.Network {
			case "dmsg":
				netType = appnet.TypeDmsg
			case "skynet":
				netType = appnet.TypeSkynet
			case "auto":
				autoNet = true // controller picks: reuse warm conn, else dmsg-now + warm skynet
			default:
				http.Error(w, "invalid network type: use 'auto', 'skynet' or 'dmsg'", http.StatusBadRequest)
				return
			}
		}

		addr := appnet.Addr{
			Net:    netType,
			PubKey: pk,
			Port:   1,
		}

		// CXO mode publishes to our own feed, with no ack, and skips the direct send paths.
		if cxoEnable || cxoGroup != "" {
			path, perr := publishCXO(data.Message)
			if perr != nil {
				http.Error(w, fmt.Sprintf("cxo publish: %v", perr), http.StatusServiceUnavailable)
				return
			}
			cxoMu.Lock()
			myPK := cxoMyPK
			cxoMu.Unlock()
			_ = path
			ev := chatEvent{
				ID:        newEventID(),
				Channel:   channelGroup,
				Transport: "cxo",
				Dir:       "out",
				From:      myPK.Hex(),
				To:        data.Recipient,
				GroupID:   cxoGroup,
				Text:      data.Message,
			}
			if cxoGroup != "" {
				// The group echoes our own message back as a group event, so
				// the page must not also get this one as a DM.
				hub.recordEvent(ev)
			} else {
				hub.publishEvent(ev)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"network":"cxo"}`)) //nolint:errcheck,gosec
			return
		}

		// Log self-sends, which take the real network path. appCl is nil in --standalone.
		self := false
		if appCl != nil {
			self = pk == appCl.Config().VisorPK
		}
		if self {
			chatLog.Infof("Self-send via %s on port %d", netType, addr.Port)
		}

		// The DM controller sends, retries, falls back, persists and mirrors. wait_ms blocks for the
		// ack, while receipts returns at once and reports later.
		opt := dm.SendOpts{ReplyTo: data.ReplyTo, Auto: autoNet}
		switch {
		case data.WaitMS > 0:
			opt.WaitAck = clampAckWait(time.Duration(data.WaitMS) * time.Millisecond)
		case data.Receipts:
			opt.RequestAck = true
		}
		res, sErr := chatCtrl.Send(ctx, pk, netType, data.Message, opt)
		if sErr != nil {
			http.Error(w, sErr.Error(), http.StatusBadRequest)
			return
		}
		if res.Parked {
			// No network reached the peer. The message waits on its inbox
			// host and the peer acks it when it comes back.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck
				"ok": true, "parked": true, "id": res.ID, "host": res.ParkHost.Hex(),
			})
			return
		}
		if data.WaitMS > 0 {
			w.Header().Set("Content-Type", "application/json")
			if res.Acked {
				_ = json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck
					"acked": true, "id": res.ID, "ms": res.Elapsed.Milliseconds(),
				})
			} else {
				w.WriteHeader(http.StatusGatewayTimeout)
				_ = json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck
					"acked": false, "id": res.ID, "reason": "timeout", "ms": opt.WaitAck.Milliseconds(),
				})
			}
		} else if data.Receipts {
			// Return the wire id so the browser can track the bubble. The controller handles a missing
			// ack, bounded by StaleAckWindow.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck
				"ok": true,
				"id": res.ID,
			})
		}
	}
}

// peerWriteTimeout bounds a response that waits on another visor (a dial, a join
// by address, a resolve); the server's 10 s WriteTimeout would drop it silently.
const peerWriteTimeout = 2 * time.Minute

// waitsOnPeer lifts the server WriteTimeout to peerWriteTimeout for one
// handler, the way /sse and /send-file clear theirs.
func waitsOnPeer(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(peerWriteTimeout)); err != nil && chatLog != nil {
			chatLog.Debugf("peer write deadline: %v", err)
		}
		h(w, r)
	}
}

// sseKeepaliveInterval is how often sseHandler writes `: ping`, so the server's WriteTimeout
// and reverse proxies do not close an idle stream.
const sseKeepaliveInterval = 15 * time.Second

func sseHandler(w http.ResponseWriter, req *http.Request) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported!", http.StatusBadRequest)
		return
	}

	// Clear the write deadline, or an idle SSE stream is cut with `unexpected EOF`.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		// A writer without deadline support can still serve, so only log it.
		chatLog.Debugf("SSE SetWriteDeadline: %v", err)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.Header().Set("X-Accel-Buffering", "no") // disable proxy buffering

	ch, unsubscribe := hub.subscribe()
	defer unsubscribe()

	// Seed the new SSE client with recent history if persistence is enabled.
	if historyStore != nil && persistSeedCount > 0 {
		recent, err := historyStore.ListRecent(persistSeedCount)
		if err != nil {
			chatLog.Debugf("SSE seed list failed: %v", err)
		} else {
			for _, m := range recent {
				sender := m.From
				if m.Outgoing {
					sender = "self"
				}
				b, _ := json.Marshal(map[string]string{ //nolint:errcheck,gosec
					"sender":  sender,
					"message": m.Text,
					"peer":    m.Peer,
					"ts":      m.Timestamp.Format(time.RFC3339),
					"history": "true",
				})
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b) //nolint:errcheck,gosec
			}
			f.Flush()
		}
	}

	// An initial comment tells the client the stream is open.
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		chatLog.Debugf("SSE initial keepalive write failed: %v", err)
		return
	}
	f.Flush()

	keepalive := time.NewTicker(sseKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", msg); err != nil {
				// The client is gone, so exit and let the hub deregister it.
				chatLog.Debugf("SSE write failed, dropping subscriber: %v", err)
				return
			}
			f.Flush()

		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				chatLog.Debugf("SSE keepalive write failed: %v", err)
				return
			}
			f.Flush()

		case <-req.Context().Done():
			chatLog.Debug("SSE connection was closed.")
			return
		}
	}
}

// eventsHandler serves GET /events?channel=<csv>&since=<seq> as SSE. Channels are dm, group,
// pair, system (opt-in) or all, and since replays up to 24h.
func eventsHandler(w http.ResponseWriter, req *http.Request) {
	if v := req.URL.Query().Get("wait"); v != "" {
		eventsWaitServe(w, req, v)
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported!", http.StatusBadRequest)
		return
	}
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		chatLog.Debugf("events SetWriteDeadline: %v", err)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.Header().Set("X-Accel-Buffering", "no")

	channels := parseEventChannels(req.URL.Query().Get("channel"))
	var since uint64
	if v := req.URL.Query().Get("since"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &since); err != nil {
			http.Error(w, "invalid since", http.StatusBadRequest)
			return
		}
	}

	ch, unsubscribe := hub.subscribeEvents(channels, since)
	defer unsubscribe()

	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		chatLog.Debugf("events initial keepalive write failed: %v", err)
		return
	}
	f.Flush()

	keepalive := time.NewTicker(sseKeepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				chatLog.Debugf("events write failed, dropping subscriber: %v", err)
				return
			}
			f.Flush()

		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				chatLog.Debugf("events keepalive write failed: %v", err)
				return
			}
			f.Flush()

		case <-req.Context().Done():
			chatLog.Debug("events connection was closed.")
			return
		}
	}
}

// Unread estimate for the host app's badge. The UI POSTs its total, since its counters are in
// localStorage, and recordEvent adds inbound messages between reports.
var (
	unreadMu    sync.Mutex
	unreadBase  int64 // what the UI last said it was showing
	unreadSince int64 // inbound messages since that report
)

func noteInboundForUnread() {
	unreadMu.Lock()
	unreadSince++
	unreadMu.Unlock()
}

// unreadHandler serves the estimate (GET → {"unread":N}) and takes the UI's
// authoritative total (POST {"unread":N}), which resets the since-counter.
func unreadHandler(w http.ResponseWriter, req *http.Request) {
	switch req.Method {
	case http.MethodGet:
		unreadMu.Lock()
		n := unreadBase + unreadSince
		unreadMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int64{"unread": n}) //nolint:errcheck,gosec
	case http.MethodPost:
		var body struct {
			Unread int64 `json:"unread"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Unread < 0 {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		unreadMu.Lock()
		unreadBase = body.Unread
		unreadSince = 0
		unreadMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// historyHandler returns JSON history for peer=<pk> and limit (default 100, max 1000).
// every_peer=1 adds the newest message of each peer the limit left out.
func historyHandler(w http.ResponseWriter, req *http.Request) {
	if historyStore == nil {
		http.Error(w, "persistence not enabled", http.StatusServiceUnavailable)
		return
	}
	peer := req.URL.Query().Get("peer")
	limit := 100
	if v := req.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &limit); err != nil || limit <= 0 {
			http.Error(w, "invalid limit", http.StatusBadRequest)
			return
		}
	}
	if limit > 1000 {
		limit = 1000
	}

	var msgs []history.Message
	var err error
	if peer != "" {
		msgs, err = historyStore.ListByPeer(peer, limit)
	} else {
		msgs, err = historyStore.ListRecent(limit)
		if err == nil && req.URL.Query().Get("every_peer") != "" {
			msgs, err = historyQuietPeers(msgs)
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Rewrite stored reply and forward envelopes into clean text plus their fields.
	for i := range msgs {
		enrichReplyMessage(&msgs[i])
		enrichForwardMessage(&msgs[i])
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(msgs) //nolint:errcheck,gosec
}

// historyQuietPeers puts the newest message of each peer missing from msgs before them.
func historyQuietPeers(msgs []history.Message) ([]history.Message, error) {
	peers, err := historyStore.Peers()
	if err != nil {
		return nil, err
	}
	present := make(map[string]bool, len(peers))
	for i := range msgs {
		present[msgs[i].Peer] = true
	}
	var quiet []history.Message
	for _, peer := range peers {
		if present[peer] {
			continue
		}
		last, err := historyStore.ListByPeer(peer, 1)
		if err != nil {
			return nil, err
		}
		quiet = append(quiet, last...)
	}
	return append(quiet, msgs...), nil
}

func historyPeersHandler(w http.ResponseWriter, _ *http.Request) {
	if historyStore == nil {
		http.Error(w, "persistence not enabled", http.StatusServiceUnavailable)
		return
	}
	peers, err := historyStore.Peers()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(peers) //nolint:errcheck,gosec
}

// statusHandler returns runtime health as JSON, with only backward-compatible additions.
// active_peer_conns and peers count this app's chat conns, not dmsg sessions.
func statusHandler(w http.ResponseWriter, _ *http.Request) {
	var connCount int
	var peers []string
	if chatCtrl != nil {
		connCount = chatCtrl.Conns()
		peers = chatCtrl.Peers()
	}
	if peers == nil {
		peers = []string{}
	}

	var subscriberCount int
	if hub != nil {
		subscriberCount = hub.clientCount()
	}

	var visorPK string
	var visorPKErr string
	if appCl != nil {
		visorPK = appCl.Config().VisorPK.Hex()
	} else if pk := cxoIdentityPK(); !pk.Null() {
		// Standalone CXO: the page needs its own key to spot its own group
		// messages coming back.
		visorPK = pk.Hex()
	} else {
		visorPKErr = "app client not initialized"
	}

	var st dm.Stats
	if chatCtrl != nil {
		st = chatCtrl.Stats()
	}
	counterMu.Lock()
	sseDrops := sseDropCount
	counterMu.Unlock()

	rxStr := ""
	if !st.LastRxAt.IsZero() {
		rxStr = st.LastRxAt.UTC().Format(time.RFC3339Nano)
	}
	sendStr := ""
	if !st.LastTxAt.IsZero() {
		sendStr = st.LastTxAt.UTC().Format(time.RFC3339Nano)
	}

	status := map[string]any{
		"visor_pk":                visorPK,
		"sse_subscribers":         subscriberCount,
		"active_peer_conns":       connCount,
		"peers":                   peers,
		"persistence_enabled":     historyOnDisk,
		"pairing_enabled":         pairEnable,
		"frame_proto_version":     frameProtoVersion,
		"schema_version":          schemaVersion,
		"app_uptime_sec":          int64(time.Since(startedAt).Seconds()),
		"inbound_msg_count":       st.InboundMsgs,
		"outbound_msg_count":      st.OutboundMsgs,
		"inbound_drop_count":      st.InboundDrops,
		"outbound_fail_count":     st.OutboundFails,
		"outbound_retry_count":    st.OutboundRetry,
		"outbound_fallback_count": st.OutboundFallbk,
		"outbound_parked_count":   st.OutboundParked,
		"inbound_parked_count":    st.InboundParked,
		"sse_drop_count":          sseDrops,
		"last_rx_ts":              rxStr,
		"last_send_ts":            sendStr,
		"max_file_size_bytes":     fileSizeLimit(),
		"max_files_total_bytes":   filesTotalLimit(),
		"files_total_used_bytes":  filesUsed(),
	}
	if visorPKErr != "" {
		status["error"] = visorPKErr
	}
	// Always set 'groups', and 'groups_error' on failure, so no groups differs from broken.
	groups, groupsErr := collectGroupHealth()
	status["groups"] = groups
	if groupsErr != "" {
		status["groups_error"] = groupsErr
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status) //nolint:errcheck,gosec
}

// groupHealth is a group's /status entry. lag_seconds is null for a group with no messages, so
// stale-feed alarms skip new groups.
type groupHealth struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Role            string    `json:"role"`
	Status          string    `json:"status"`
	MembersCount    int       `json:"members_count"`
	LastMessageAt   time.Time `json:"last_message_at,omitempty"`
	LagSeconds      *int64    `json:"lag_seconds"`
	SubscriberAlive bool      `json:"subscriber_alive"`
	// SubDropCount is the group inbox's fan-out drop count. It is inbox-wide, so every entry
	// repeats it (see visor.GroupInfo.SubDropCount).
	SubDropCount uint64 `json:"sub_drop_count"`
}

// collectGroupHealth returns group health over the pair RPC, as the visor owns group.Manager,
// plus "pair-rpc-disabled" or "rpc-error: ..." on failure.
func collectGroupHealth() ([]groupHealth, string) {
	if !pairRPCAlive() {
		return []groupHealth{}, "pair-rpc-disabled"
	}
	var infos []visorapi.GroupInfo
	err := pairRPCCall("GroupList", func(c visorapi.API) error {
		out, e := c.GroupList()
		infos = out
		return e
	})
	if err != nil {
		chatLog.Debugf("status: GroupList RPC failed: %v", err)
		// Truncate the err so a long upstream chain doesn't bloat
		// /status responses or wrap unprintable bytes through HTTP.
		es := err.Error()
		if len(es) > 200 {
			es = es[:200] + "…"
		}
		return []groupHealth{}, "rpc-error: " + es
	}
	out := make([]groupHealth, 0, len(infos))
	now := time.Now().UTC()
	for _, g := range infos {
		gh := groupHealth{
			ID:              g.ID,
			Name:            g.Name,
			Role:            string(g.Role),
			Status:          string(g.Status),
			MembersCount:    len(g.Members),
			LastMessageAt:   g.LastMessageAt,
			SubscriberAlive: g.SubscriberAlive,
			SubDropCount:    g.SubDropCount,
		}
		if !g.LastMessageAt.IsZero() {
			lag := max(int64(now.Sub(g.LastMessageAt).Seconds()), 0)
			gh.LagSeconds = &lag
		}
		out = append(out, gh)
	}
	return out, ""
}

// onChatEvent bridges the DM controller's messages to the SSE hub. The event id is the
// envelope id when present, so reply_to_id resolves to it.
func onChatEvent(ev dm.Event) {
	id := ev.ID
	if id == "" {
		id = newEventID()
	}
	from, to := ev.Peer, ""
	request := false
	if ev.Dir == "out" {
		from = ""
		if appCl != nil {
			from = appCl.Config().VisorPK.Hex()
		}
		to = ev.Peer
		// Writing to someone first is letting them in.
		if privacyStore.Approval() && !privacyStore.Accepted(ev.Peer) {
			if err := privacyStore.Accept(ev.Peer); err != nil {
				appLog("privacy: accept %s: %v", ev.Peer, err)
			}
		}
	} else {
		request = inboundVerdict(ev.Peer) == privacy.Request
	}
	hub.publishEvent(chatEvent{
		ID:        id,
		Channel:   channelDM,
		Transport: ev.Network,
		Dir:       ev.Dir,
		From:      from,
		To:        to,
		Text:      ev.Text,
		ReplyToID: ev.ReplyTo,
		Len:       len(ev.Text),
		Request:   request,
	})
	// Host-OS notification when no capable browser UI is showing it. Inbound
	// only — our own outbound mirror is not news to this host.
	switch {
	case ev.Dir != "in":
	case request:
		notifyOSInboundThread(ev.Peer, ev.Peer, "Message request",
			displayName(ev.Peer)+": "+notifPreview(ev.Text))
	default:
		notifyOSInboundThread(ev.Peer, ev.Peer, displayName(ev.Peer), notifPreview(ev.Text))
	}
}

// persistMessage stores a message when history is on. An error is only logged, so it
// never holds up the delivery.
func persistMessage(msg history.Message) {
	if historyStore == nil {
		return
	}
	if err := historyStore.Append(msg); err != nil {
		switch {
		case errors.Is(err, history.ErrRateLimited),
			errors.Is(err, history.ErrTooLarge),
			errors.Is(err, history.ErrStorageFull),
			errors.Is(err, history.ErrNotWhitelisted):
			chatLog.Debugf("history: dropped %s (%v)", msg.Peer, err)
		default:
			appLog("history: backend error: %v", err)
		}
	}
}

// openHistoryStore constructs the bolt history store from CLI flags.
func openHistoryStore() error {
	dbPath := persistDBPath
	if dbPath == "" {
		// A given --persist-db is used verbatim, and the default is named for the identity.
		dbPath = identityStatePath(stateDir(), identityScope(), "skychat-history.db")
	}

	limits := history.Limits{
		MaxMessageSize:    persistMaxMsgSize,
		PerPeerRatePerMin: persistPerPeerRate,
		PerPeerCap:        persistPerPeerCap,
		TotalCapBytes:     int64(persistTotalCapMB) * 1024 * 1024,
		TTL:               time.Duration(persistTTLDays) * 24 * time.Hour,
	}
	if persistWhitelistFile != "" {
		wl, err := loadWhitelist(persistWhitelistFile)
		if err != nil {
			return fmt.Errorf("load whitelist: %w", err)
		}
		limits.WhitelistOnly = true
		limits.Whitelist = wl
	}

	s, err := history.NewBoltStore(dbPath, limits)
	if err != nil {
		return err
	}
	historyStore = s
	appLog("Persistence enabled: db=%s cap=%dMB per-peer=%d ttl=%dd whitelist=%v",
		dbPath, persistTotalCapMB, persistPerPeerCap, persistTTLDays, limits.WhitelistOnly)
	return nil
}

// loadWhitelist reads a file with one peer PK hex per line (ignoring blanks
// and lines starting with #).
func loadWhitelist(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return nil, err
	}
	wl := make(map[string]bool)
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		wl[line] = true
	}
	return wl, nil
}

// ipcStartupDelay gives the visor's IPC server time to start. It is a var for tests.
var ipcStartupDelay = 5 * time.Second

// ipcConn is the part of *ipc.Client the signal handler uses, so tests can script Read.
type ipcConn interface {
	Read() (*ipc.Message, error)
	Close()
}

func handleIPCSignal(client *ipc.Client) {
	time.Sleep(ipcStartupDelay)
	if client == nil {
		appLog("Unable to create IPC Client: server is non-existent")
		return
	}
	ipcSignalLoop(client)
}

// ipcSignalLoop drains IPC messages until a shutdown signal or a read error,
// then closes the client.
func ipcSignalLoop(client ipcConn) {
	for {
		m, err := client.Read()
		if err != nil {
			// A read error is terminal, as golang-ipc closes the channel and the loop would spin. Stop the
			// handler, and the app keeps serving without shutdown-via-IPC.
			appLog("%s IPC read error, stopping IPC handler: %v", skyenv.SkychatName, err)
			break
		}

		if m != nil {
			if m.MsgType == skyenv.IPCShutdownMessageType {
				appLog("Stopping %s via IPC", skyenv.SkychatName)
				break
			}
		}

	}
	client.Close()
}

// openMemoryHistory is the history of a run without --persist, so the chat
// page still shows the threads of this run.
func openMemoryHistory() history.Store {
	limits := history.DefaultLimits()
	limits.PerPeerRatePerMin = 0
	limits.TTL = 0
	s, err := history.NewMemStore(limits)
	if err != nil {
		appLog("memory history: %v", err)
		return nil
	}
	return s
}
