// Package pty pkg/pty/ui.go c3-vis-pty
package pty

import (
	"bytes"
	"context"
	stdjson "encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
)

const (
	wsCols = 100
	wsRows = 30
)

// UIConfig configures the dmsgpty-ui.
type UIConfig struct {
	CmdName string
	CmdArgs []string
}

// DefaultUIConfig returns the default UI config.
func DefaultUIConfig() UIConfig {
	return UIConfig{
		CmdName: DefaultCmd,
		CmdArgs: nil,
	}
}

// UI connects to a dmsgpty-host and exposes a pty via a web UI.
type UI struct {
	log    logging.FieldLogger
	conf   UIConfig
	dialer UIDialer
}

// NewUI creates a new dmsgpty-ui was a given dailer and config.
func NewUI(dialer UIDialer, conf UIConfig) *UI {
	if dialer == nil {
		panic("NewUI: dialer cannot be nil")
	}
	return &UI{
		log:    logging.MustGetLogger("pty-ui"),
		conf:   conf,
		dialer: dialer,
	}
}

// Logger returns the internal logger.
func (ui *UI) Logger() logging.FieldLogger {
	return ui.log
}

// SetLogger sets the internal logger.
// This should be called before serving .Handler()
func (ui *UI) SetLogger(log logging.FieldLogger) {
	ui.log = log
}

// bannerWideCols is the width of bannerWide.
const bannerWideCols = 68

// bannerSizeWait is how long the banner waits for the browser to send its size.
const bannerSizeWait = time.Second

const bannerWide = `
███████╗██╗  ██╗██╗   ██╗██████╗ ████████╗██╗   ██╗     ██╗   ██╗██╗
██╔════╝██║ ██╔╝╚██╗ ██╔╝██╔══██╗╚══██╔══╝╚██╗ ██╔╝     ██║   ██║██║
███████╗█████╔╝  ╚████╔╝ ██████╔╝   ██║    ╚████╔╝█████╗██║   ██║██║
╚════██║██╔═██╗   ╚██╔╝  ██╔═══╝    ██║     ╚██╔╝ ╚════╝██║   ██║██║
███████║██║  ██╗   ██║   ██║        ██║      ██║        ╚██████╔╝██║
╚══════╝╚═╝  ╚═╝   ╚═╝   ╚═╝        ╚═╝      ╚═╝         ╚═════╝ ╚═╝
`

// bannerStacked is bannerWide in three parts, for a phone screen.
const bannerStacked = `
███████╗██╗  ██╗██╗   ██╗
██╔════╝██║ ██╔╝╚██╗ ██╔╝
███████╗█████╔╝  ╚████╔╝
╚════██║██╔═██╗   ╚██╔╝
███████║██║  ██╗   ██║
╚══════╝╚═╝  ╚═╝   ╚═╝
██████╗ ████████╗██╗   ██╗
██╔══██╗╚══██╔══╝╚██╗ ██╔╝
██████╔╝   ██║    ╚████╔╝
██╔═══╝    ██║     ╚██╔╝
██║        ██║      ██║
╚═╝        ╚═╝      ╚═╝
██╗   ██╗██╗
██║   ██║██║
██║   ██║██║
██║   ██║██║
╚██████╔╝██║
 ╚═════╝ ╚═╝
`

func (ui *UI) writeBanner(w io.Writer, uiAddr string, sID int32, cols int) error {
	// ANSI Shadow font (https://patorjk.com/software/taag/?f=ANSI%20Shadow).
	// No enclosing box around the header values — the PTY-HOST (66-char
	// PK) and UI-URL (PK embedded in the URL) overflow any reasonable
	// fixed-width box. Drop the box; print the header values flush-left
	// with a blank-line gap above and below.
	title := bannerWide
	if cols > 0 && cols < bannerWideCols {
		title = bannerStacked
	}
	format := title + `
  PTY-HOST  %s
  UI-URL    %s
  UI-SID    %d

`
	var b bytes.Buffer
	if _, err := fmt.Fprintf(&b, format, ui.dialer.AddrString(), uiAddr, sID); err != nil {
		return err
	}
	for {
		line, err := b.ReadBytes('\n')
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return err
		}
		if _, err := w.Write(append(line, '\r')); err != nil {
			return err
		}
	}
}

// Handler returns a http handler that serves the dmsgpty-ui.
func (ui *UI) Handler(customCommands map[string][]string) http.HandlerFunc {
	var sc atomic.Int32 // session counter
	return func(w http.ResponseWriter, r *http.Request) {
		log := ui.log.WithField("remote_addr", r.RemoteAddr)

		// ensure http method is GET
		if r.Method != http.MethodGet {
			err := fmt.Errorf("http method %s is invalid for path %s", r.Method, r.URL.EscapedPath())
			writeError(log, w, r, err, http.StatusMethodNotAllowed)
			return
		}

		// serve web page. No other site may frame it: a hidden frame could
		// otherwise open a terminal through the browser's whitelisted proxy.
		if !isWebsocket(r.Header) {
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			termPage.ServeHTTP(w, r)
			return
		}

		// serve terminal
		sID := sc.Add(1)
		log = log.WithField("ui_sid", sID)
		log.Debug("Serving terminal websocket...")
		defer func() { log.Debugf("Terminal closed: %d terminals left open.", sc.Add(-1)+1) }()

		acceptUISocket(w, r, log, func(ws *uiSocket) { ui.serveTerminal(r, log, ws, sID, customCommands) })
	}
}

// serveTerminal runs one terminal over an accepted websocket.
func (ui *UI) serveTerminal(r *http.Request, log logging.FieldLogger, ws *uiSocket, sID int32, customCommands map[string][]string) {
	{
		var err error
		// Binary mode for PTY data; text mode fails on non-UTF-8 bytes.
		wsConn := ws.Conn()

		// open pty. ?scheme=dmsg / ?scheme=skynet lets an operator force a
		// transport when the default (skynet-first) is wedged to this peer;
		// dialers that don't support schemes ignore it and use Dial().
		logWS(wsConn, "Dialing...")
		var ptyConn net.Conn
		if scheme := r.URL.Query().Get("scheme"); scheme != "" {
			if sd, ok := ui.dialer.(SchemeUIDialer); ok {
				log.WithField("scheme", scheme).Debug("Dialing pty with operator-forced scheme.")
				ptyConn, err = sd.DialScheme(scheme)
			} else {
				ptyConn, err = ui.dialer.Dial()
			}
		} else {
			ptyConn, err = ui.dialer.Dial()
		}
		if err != nil {
			writeWSError(log, wsConn, err)
			return
		}
		defer func() { log.WithError(ptyConn.Close()).Debug("Closed ptyConn.") }()
		defer context.AfterFunc(r.Context(), func() { _ = ptyConn.Close() })() //nolint:errcheck

		logWS(wsConn, "Opening pty...")
		ptyC, err := NewPtyClient(ptyConn)
		if err != nil {
			writeWSError(log, wsConn, err)
			return
		}
		// A persistent session outlives this websocket, so a dropped page can
		// reattach it by id; stopping it here would kill the shell it wants.
		persistent := false
		defer func() {
			if persistent {
				log.WithError(ptyC.Detach()).Debug("Detached ptyC.")
				return
			}
			log.WithError(ptyC.Close()).Debug("Closed ptyC.")
		}()

		// Resolve to a pty session: reattach when the browser passed a ?sid=
		// (reconnect), else start fresh. A fresh persistent session yields an id
		// we hand the browser so its next reconnect can reattach the same shell.
		reqSID := r.URL.Query().Get("sid")
		newSID, reattached, err := ui.startOrAttach(ptyC, reqSID)
		if err != nil {
			writeWSError(log, wsConn, err)
			return
		}
		persistent = newSID != "" || reattached
		if newSID != "" {
			sendSessionID(r.Context(), ws, newSID)
			log.WithField("session", newSID).Debug("Started persistent pty session.")
		}
		if reattached {
			log.WithField("session", reqSID).Debug("Reattached to persistent pty session.")
		}

		// Keepalive: send a websocket PING every 10s. The browser's ws library
		// auto-pongs, so this keeps BOTH directions warm (NAT/proxies silently
		// drop idle conns) AND detects a dead peer — Ping errors when no pong
		// returns, so we close the session cleanly instead of leaving a
		// half-open conn that surfaces later as an "inexplicable" error. The
		// old null-byte DATA frame only warmed server->browser and couldn't
		// notice a dead browser.
		go func() {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-t.C:
					pctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
					err := ws.Ping(pctx)
					cancel()
					if err != nil {
						_ = ws.Close("keepalive ping failed") //nolint:errcheck
						return
					}
				}
			}
		}()

		// Create WebSocket reader that handles resize messages
		wsReader := newWSReader(ws, ptyC, log, r)
		defer func() {
			if err := wsReader.Close(); err != nil {
				log.WithError(err).Debug("Error closing wsReader")
			}
		}()

		// io
		done, once := make(chan struct{}), new(sync.Once)
		closeDone := func() { once.Do(func() { close(done) }) }

		// dmsg-stream keepalive. The interactive pty rides a dmsg stream
		// whose 2-minute idle read deadline (StreamIdleTimeout) is
		// refreshed only on a successful read. An idle terminal (no
		// typing, no shell output) produces no reads, so the stream would
		// otherwise be torn down every ~2 minutes. A periodic no-op Ping
		// RPC forces a response read well within that window — the dmsg
		// analog of SSH's ServerAliveInterval. (The ws Ping above only
		// warms the browser<->hypervisor websocket, not the dmsg stream.)
		go func() {
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-done:
					return
				case <-t.C:
					if err := ptyC.Ping(); err != nil {
						// Stream gone; the output pump closes the session.
						return
					}
				}
			}
		}()

		// Keystrokes reach the pty through one writer, in order. Writes in
		// flight at once could be reordered: the host serves RPC calls
		// concurrently. What arrives during a write goes in the next, so a
		// paste costs fewer round trips rather than one per key.
		var (
			inMu  sync.Mutex
			inBuf []byte
			inSig = make(chan struct{}, 1)
		)
		go func() {
			defer closeDone()
			for {
				select {
				case <-done:
					return
				case <-inSig:
				}
				inMu.Lock()
				b := inBuf
				inBuf = nil
				inMu.Unlock()
				if len(b) > 0 {
					if _, err := ptyC.Write(b); err != nil {
						return
					}
				}
			}
		}()
		go func() {
			defer closeDone()
			buf := make([]byte, 4096)
			for {
				n, rerr := wsReader.Read(buf)
				if n > 0 {
					inMu.Lock()
					inBuf = append(inBuf, buf[:n]...)
					inMu.Unlock()
					select {
					case inSig <- struct{}{}:
					default:
					}
				}
				if rerr != nil {
					return
				}
			}
		}()

		// The banner + startup commands belong to a fresh session only — on a
		// reattach the replayed ring already carries the prior screen, and
		// re-running the commands would double-execute them.
		if !reattached {
			// The browser sends its size first, which decides the banner that fits.
			cols := 0
			select {
			case cols = <-wsReader.sized:
			case <-done:
			case <-time.After(bannerSizeWait):
			}
			uiAddr := fmt.Sprintf("(%s) %s%s", r.Proto, r.Host, r.URL.Path)
			if err := ui.writeBanner(wsConn, uiAddr, sID, cols); err != nil {
				err := fmt.Errorf("failed to write banner: %w", err)
				writeWSError(log, wsConn, err)
				return
			}
		}

		// urlCommands joins any ?commands= query into one bash chain.
		// Skip the write entirely when there's nothing to send — a
		// bare "\n" gets interpreted by the pty as Enter and the
		// shell re-renders the prompt, producing a doubled-prompt
		// on every fresh session.
		if !reattached {
			if cmdStr := urlCommands(r, customCommands); cmdStr != "" {
				ptyC.Write([]byte(cmdStr)) //nolint
			}
		}

		go func() {
			// Buffer PTY output and flush periodically to reduce WebSocket message count
			bw := newBufferedWSWriter(wsConn, 16*time.Millisecond)
			defer bw.Close()         //nolint:errcheck
			_, _ = io.Copy(bw, ptyC) //nolint:errcheck
			closeDone()
		}()
		<-done

		// The session ended — the pty stream dropped, the shell exited, or a
		// keepalive failed. Tell the browser explicitly instead of leaving a
		// frozen, blank-looking terminal, so the user reloads to reconnect
		// rather than wondering whether it has hung.
		logWS(wsConn, "\r\n\x1b[33m[skywire: session closed — reload the page to reconnect]\x1b[0m\r\n")
	}
}

func isWebsocket(h http.Header) bool {
	return h.Get("Upgrade") == "websocket"
}

// startOrAttach resolves this websocket to a pty session. When sid is non-empty
// (a browser reconnect) it tries to reattach to that persistent session,
// replaying buffered output; on any attach failure (session reaped, wrong
// owner) it falls back to starting fresh. A fresh start uses StartSession to get
// a session id the browser can stash for its next reconnect; against an older
// host without persistence (StartSession returns "method not found") it falls
// back to the classic StartWithSize and returns an empty id (no reconnect
// continuity, unchanged behavior). Returns (newSessionID, reattached, err):
// newSessionID is non-empty only when a NEW persistent session was created.
func (ui *UI) startOrAttach(ptyC *PtyClient, sid string) (string, bool, error) {
	size, env, err := ui.uiWinSize()
	if err != nil {
		return "", false, err
	}
	if sid != "" {
		if aerr := ptyC.Attach(sid); aerr == nil {
			// Reattached: match the (possibly resized) browser terminal.
			_ = ptyC.SetPtySize(size) //nolint:errcheck
			return "", true, nil
		}
		// Session gone or not ours — fall through to a fresh start.
	}
	newSID, serr := ptyC.StartSession(ui.conf.CmdName, ui.conf.CmdArgs, size, env)
	if serr != nil {
		if isRPCMethodNotFound(serr) {
			// Old host without persistence: classic one-shot start.
			return "", false, ptyC.StartWithSize(ui.conf.CmdName, ui.conf.CmdArgs, size, env)
		}
		return "", false, serr
	}
	return newSID, false, nil
}

// isRPCMethodNotFound reports whether err is net/rpc's "method not found" — the
// signal that the remote host predates a given RPC (here StartSession), so the
// caller can degrade gracefully instead of treating it as a hard failure.
func isRPCMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "can't find method") || strings.Contains(s, "can't find service")
}

// sessionCtrlMsg is the JSON control frame the server sends the browser (as a
// websocket TEXT frame, distinct from the binary pty data) to hand it the
// persistent session id. The browser stashes it and passes it back as ?sid= on
// reconnect so the same shell is reattached.
type sessionCtrlMsg struct {
	Type string `json:"type"` // always "session"
	ID   string `json:"id"`
}

// sendSessionID delivers the persistent session id to the browser over a TEXT
// frame. Best-effort: a failure here only costs reconnect continuity, not the
// session itself.
func sendSessionID(ctx context.Context, ws *uiSocket, sid string) {
	b, err := stdjson.Marshal(sessionCtrlMsg{Type: "session", ID: sid})
	if err != nil {
		return
	}
	_ = ws.WriteText(ctx, b) //nolint:errcheck
}

// ErrorJSON displays errors in JSON format.
type ErrorJSON struct {
	ErrorCode int    `json:"error_code"`
	ErrorMsg  string `json:"error_msg"`
}

func logWS(conn net.Conn, msg string) {
	_, _ = fmt.Fprintf(conn, "[skypty-ui] Status: %s\r", msg) //nolint:errcheck
}

func writeWSError(log logging.FieldLogger, wsConn net.Conn, err error) {
	log.WithError(err).
		WithField("remote_addr", wsConn.RemoteAddr()).
		Error()
	errB := append([]byte("[skypty-ui] Error: "+err.Error()), '\n', '\r')
	if _, err := wsConn.Write(errB); err != nil {
		log.WithError(err).Error("Failed to write error msg to ws conn.")
	}
	logWS(wsConn, "Stopped!")
}

func writeError(log logging.FieldLogger, w http.ResponseWriter, r *http.Request, err error, code int) {
	log.WithError(err).
		WithField("http_status", code).
		WithField("remote_addr", r.RemoteAddr).
		Error()
	httputil.WriteJSON(w, r, code, ErrorJSON{
		ErrorCode: code,
		ErrorMsg:  err.Error(),
	})
}

func urlCommands(r *http.Request, customCommands map[string][]string) string {
	// DMSGPTYTERM=1 used to be exported here as a marker the legacy
	// bash autoconfig checked to skip its own service-restart step
	// (avoiding a self-interrupt when operators installed skywire from
	// inside a dmsgpty session). Replaced by NOAUTOCONFIG=true, which
	// the Go autoconfig honors at the top of its Run handler — set it
	// before `apt install` / `yay -S` to install without auto-restart,
	// then run `systemctl start skywire-autoconfig.service` from
	// outside the pty to configure + restart.
	var commands []string
	if commandsQuery, ok := r.URL.Query()["commands"]; ok {
		if len(commandsQuery[0]) > 0 {
			commands = append(commands, strings.Split(commandsQuery[0], ",")...)
		}
	}
	// Only the visor's own named commands run by themselves. Anything else
	// is typed for the person to run with Enter, so a link cannot run it.
	named := true
	for i, command := range commands {
		if val, ok := customCommands[command]; ok {
			commands[i] = strings.Join(val, " && ")
		} else {
			named = false
		}
	}
	if len(commands) == 0 {
		return ""
	}
	line := strings.Join(commands, " && ")
	// A newline in the query would press Enter for the person.
	if !named && strings.ContainsFunc(line, unicode.IsControl) {
		return ""
	}
	if named {
		line += "\n"
	}
	return line
}

// resizeMsg represents a terminal resize message from the client.
type resizeMsg struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// wsReader reads from a WebSocket connection, handling resize messages separately.
// Resize messages are JSON objects with type="resize", cols, and rows fields.
// All other data is passed through to the PTY.
type wsReader struct {
	ws     *uiSocket
	ptyC   *PtyClient
	log    logging.FieldLogger
	ctx    *http.Request
	closed bool
	mu     sync.Mutex
	buf    []byte   // buffered remainder from previous read
	sized  chan int // the columns of the first resize message
}

func newWSReader(ws *uiSocket, ptyC *PtyClient, log logging.FieldLogger, r *http.Request) *wsReader {
	return &wsReader{
		ws:    ws,
		ptyC:  ptyC,
		log:   log,
		ctx:   r,
		sized: make(chan int, 1),
	}
}

func (wr *wsReader) Read(p []byte) (int, error) {
	for {
		wr.mu.Lock()
		if wr.closed {
			wr.mu.Unlock()
			return 0, io.EOF
		}
		// Return buffered remainder from a previous read first.
		if len(wr.buf) > 0 {
			n := copy(p, wr.buf)
			wr.buf = wr.buf[n:]
			if len(wr.buf) == 0 {
				wr.buf = nil
			}
			wr.mu.Unlock()
			return n, nil
		}
		wr.mu.Unlock()

		text, data, err := wr.ws.Read(wr.ctx.Context())
		if err != nil {
			return 0, err
		}

		// Try to parse as resize message
		if text && len(data) > 0 && data[0] == '{' {
			var msg resizeMsg
			if err := stdjson.Unmarshal(data, &msg); err == nil && msg.Type == "resize" {
				// Handle resize (with bounds checking for uint16)
				if msg.Cols > 0 && msg.Rows > 0 && msg.Cols <= 0xFFFF && msg.Rows <= 0xFFFF {
					select {
					case wr.sized <- msg.Cols:
					default:
					}
					size := &WinSize{
						Cols: uint16(msg.Cols), //nolint:gosec // bounds checked above
						Rows: uint16(msg.Rows), //nolint:gosec // bounds checked above
						X:    uint16(msg.Cols), //nolint:gosec // bounds checked above
						Y:    uint16(msg.Rows), //nolint:gosec // bounds checked above
					}
					if err := wr.ptyC.SetPtySize(size); err != nil {
						wr.log.WithError(err).Debug("Failed to set PTY size")
					} else {
						wr.log.WithField("cols", msg.Cols).WithField("rows", msg.Rows).Debug("Resized PTY")
					}
				}
				continue // Don't pass resize message to PTY, read next message
			}
		}

		// Regular data - copy to output buffer, save remainder
		n := copy(p, data)
		if n < len(data) {
			wr.mu.Lock()
			wr.buf = append([]byte(nil), data[n:]...)
			wr.mu.Unlock()
		}
		return n, nil
	}
}

func (wr *wsReader) Close() error {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	wr.closed = true
	return nil
}

// bufferedWSWriter batches writes and flushes them periodically to reduce
// the number of WebSocket messages, improving performance for high-frequency output.
type bufferedWSWriter struct {
	conn     net.Conn
	buf      []byte
	mu       sync.Mutex
	closed   bool
	interval time.Duration
	done     chan struct{}
	wake     chan struct{}
}

func newBufferedWSWriter(conn net.Conn, flushInterval time.Duration) *bufferedWSWriter {
	bw := &bufferedWSWriter{
		conn:     conn,
		buf:      make([]byte, 0, 4096),
		interval: flushInterval,
		done:     make(chan struct{}),
		wake:     make(chan struct{}, 1),
	}
	go bw.flushLoop()
	return bw
}

func (bw *bufferedWSWriter) Write(p []byte) (int, error) {
	bw.mu.Lock()
	if bw.closed {
		bw.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	wasEmpty := len(bw.buf) == 0
	bw.buf = append(bw.buf, p...)
	bw.mu.Unlock()
	// Nudge the flusher on an idle->first-write so interactive echo (the PTY
	// echoing each keystroke) flushes promptly instead of waiting out a fixed
	// tick. Non-blocking: the data is already buffered; this is only a signal.
	if wasEmpty {
		select {
		case bw.wake <- struct{}{}:
		default:
		}
	}
	return len(p), nil
}

// flushLoop coalesces output bursts — it never writes more than once per
// interval, but flushes an idle->first-write immediately. The old fixed ticker
// added up to `interval` of latency to EVERY keystroke's echo; waking on write
// makes interactive echo prompt while still batching high-frequency bulk output.
func (bw *bufferedWSWriter) flushLoop() {
	var lastFlush time.Time
	for {
		select {
		case <-bw.wake:
			if wait := bw.interval - time.Since(lastFlush); wait > 0 {
				t := time.NewTimer(wait)
				select {
				case <-t.C:
				case <-bw.done:
					t.Stop()
					bw.flush() // Final flush
					return
				}
			}
			bw.flush()
			lastFlush = time.Now()
		case <-bw.done:
			bw.flush() // Final flush
			return
		}
	}
}

func (bw *bufferedWSWriter) flush() {
	bw.mu.Lock()
	if len(bw.buf) == 0 {
		bw.mu.Unlock()
		return
	}
	data := bw.buf
	bw.buf = make([]byte, 0, 4096)
	bw.mu.Unlock()

	_, _ = bw.conn.Write(data) //nolint:errcheck
}

func (bw *bufferedWSWriter) Close() error {
	bw.mu.Lock()
	if bw.closed {
		bw.mu.Unlock()
		return nil
	}
	bw.closed = true
	bw.mu.Unlock()
	close(bw.done)
	return nil
}
