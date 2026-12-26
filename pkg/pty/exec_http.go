// Package pty pkg/pty/exec_http.go c3-vis-pty
// Streaming one-shot exec as HTTP/1.1 over a dmsgpty stream, so output is not buffered or
// capped and the exit code is a trailer. The dmsgpty whitelist is the only ACL.
package pty

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// JSON here is the package-level fastjson codec declared in whitelist.go,
// not encoding/json — the package already binds that name.

// Endpoint and media types.
const (
	// execHTTPPath is the only route served, since each conn runs one command.
	execHTTPPath = "/exec"

	// execStreamMediaType selects the framed body. Other clients, such as curl, get text/plain
	// with stdout and stderr interleaved, so the subsystem can be debugged with standard tools.
	execStreamMediaType = "application/vnd.skywire.exec-stream.v1"
)

// Trailers carry the exit status because it is known only after the body (RFC 9110 §6.5).
const (
	trailerExitCode   = "X-Exec-Exit-Code"
	trailerTimedOut   = "X-Exec-Timed-Out"
	trailerDurationMS = "X-Exec-Duration-Ms"
	trailerError      = "X-Exec-Error"
)

// Stream tags for frames of [1 byte tag][4 byte big-endian length][payload], which multiplex
// stdout and stderr in one body. Length prefixes avoid escaping arbitrary bytes.
const (
	execFrameKeepalive byte = 0
	execFrameStdout    byte = 1
	execFrameStderr    byte = 2
)

// execStreamFrameHdr is the frame header size: tag + uint32 length.
const execStreamFrameHdr = 5

// execStreamMaxFrame bounds one frame so a bad length prefix cannot force a huge allocation.
// Total output is unbounded by design.
const execStreamMaxFrame = 1 << 20 // 1 MiB

// execStreamKeepalive sends empty frames so a silent command does not hit the 2 minute dmsg
// idle timeout. It also detects a gone client, which takes up to two intervals.
const execStreamKeepalive = 5 * time.Second

// execStreamDefaultTimeout and execStreamMaxTimeout are long because nothing is buffered.
// They only stop a command whose caller has gone away.
const (
	execStreamDefaultTimeout = 30 * time.Minute
	execStreamMaxTimeout     = 24 * time.Hour
)

// ExecStreamReq is the JSON request body, mirroring CommandExecReq. Stdin is capped and not
// streamed, since interactive input belongs to Start.
type ExecStreamReq struct {
	Name      string   `json:"name"`
	Arg       []string `json:"arg,omitempty"`
	Env       []string `json:"env,omitempty"`
	Stdin     []byte   `json:"stdin,omitempty"`
	TimeoutMS int64    `json:"timeout_ms,omitempty"`
}

// writeExecFrame emits one frame. Callers writing from several goroutines
// must hold a mutex — a frame is two writes and they must not interleave.
func writeExecFrame(w io.Writer, tag byte, payload []byte) error {
	var hdr [execStreamFrameHdr]byte
	hdr[0] = tag
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload))) //nolint:gosec // bounded by execStreamMaxFrame at every call site
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := w.Write(payload)
	return err
}

// execStreamWriter writes tagged frames for exec.Cmd. The mutex is shared with the
// keepalive, and each write is flushed or net/http would buffer 2 KiB.
type execStreamWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	f      http.Flusher
	tag    byte
	framed bool
	// gone cancels the command when a write fails. net/http does not cancel r.Context() on write
	// errors, so without it the command of a gone client runs until its timeout.
	gone context.CancelFunc
}

func (sw execStreamWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()

	if !sw.framed {
		n, err := sw.w.Write(p)
		sw.f.Flush()
		if err != nil && sw.gone != nil {
			sw.gone()
		}
		return n, err
	}
	// os/exec hands us whatever the pipe returned, which can exceed one
	// frame. Chunk rather than reject: the caller cannot control the size.
	for off := 0; off < len(p); {
		end := min(off+execStreamMaxFrame, len(p))
		if err := writeExecFrame(sw.w, sw.tag, p[off:end]); err != nil {
			if sw.gone != nil {
				sw.gone()
			}
			return off, err
		}
		off = end
	}
	sw.f.Flush()
	return len(p), nil
}

// handleExecStream returns the ExecStreamURI handler, one command per conn. It serves the
// conn with net/http through a one-conn listener to keep chunked encoding and trailers.
func handleExecStream(h *Host) connHandleFunc {
	return func(ctx context.Context, uri *url.URL, conn net.Conn) error {
		log := logging.MustGetLogger("dmsgpty:exec-stream")
		if h != nil && h.dmsgC != nil {
			if ml := h.dmsgC.MasterLogger(); ml != nil {
				log = ml.PackageLogger("dmsgpty:exec-stream")
			}
		}

		var user *runAs
		if h != nil {
			if refusal := h.keyAccessShellRefusal(remotePKFromCtx(ctx)); refusal != nil {
				_ = conn.Close() //nolint:errcheck
				return refusal
			}
			var err error
			if user, err = h.keyRunAs(remotePKFromCtx(ctx), subsystemURIUser(uri)); err != nil {
				_ = conn.Close() //nolint:errcheck
				return err
			}
		}

		srv := newExecStreamServer(execStreamHandler(ctx, log, user))

		// Close the conn on ctx-cancel so a host shutdown tears the session
		// down deterministically, as the sftp subsystem does.
		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = conn.Close() //nolint:errcheck
			case <-done:
			}
		}()
		defer close(done)

		lis := &singleConnListener{conn: conn, released: make(chan struct{})}
		err := srv.Serve(lis)
		// A closed listener is the normal end of a session.
		if err != nil && (errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed)) {
			return nil
		}
		if err != nil {
			log.WithError(err).Debug("exec-stream: serve ended with error.")
		}
		return err
	}
}

// WriteTimeout must stay zero, as it caps total handler runtime. ReadTimeout is safe only
// because the handler reads r.Body to EOF, after which net/http clears the read deadline.
const (
	execStreamReadHeaderTimeout = 10 * time.Second
	execStreamReadTimeout       = 30 * time.Second
)

// newExecStreamServer builds the one-conn HTTP server. Factored out so the
// deadline choices above are testable rather than merely asserted.
func newExecStreamServer(h http.Handler) *http.Server {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: execStreamReadHeaderTimeout,
		ReadTimeout:       execStreamReadTimeout,
		WriteTimeout:      0,
		// Torn dmsg streams are routine, so they must not reach stderr through the default logger.
		ErrorLog: stdlog.New(io.Discard, "", 0),
	}
	// Without this the server waits for a second request and the stream lingers until idle
	// timeout.
	srv.SetKeepAlivesEnabled(false)
	return srv
}

// singleConnListener yields one conn, then blocks until it is closed. Otherwise Serve
// returns early and the mux closes the conn under a running command.
type singleConnListener struct {
	conn     net.Conn
	once     sync.Once
	released chan struct{}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	var first bool
	l.once.Do(func() { first = true })
	if first {
		return &closeNotifyConn{Conn: l.conn, closed: l.released}, nil
	}
	<-l.released
	return nil, net.ErrClosed
}

func (l *singleConnListener) Close() error { return nil }

func (l *singleConnListener) Addr() net.Addr { return l.conn.LocalAddr() }

// closeNotifyConn signals the listener when net/http is done with the conn.
type closeNotifyConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *closeNotifyConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.closed) })
	return err
}

// execStreamHandler is the HTTP side. Every failure before the body is a status code with a
// plain text reason, so a client never waits on a silent stream.
func execStreamHandler(hostCtx context.Context, log *logging.Logger, user *runAs) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "exec-stream: POST "+execHTTPPath+" only", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != execHTTPPath {
			http.Error(w, "exec-stream: unknown path "+r.URL.Path, http.StatusNotFound)
			return
		}

		// Read the request under the same bound the buffered path puts on
		// stdin, plus room for the JSON envelope around it.
		body, err := io.ReadAll(io.LimitReader(r.Body, execMaxStdinBytes+(1<<16)))
		if err != nil {
			http.Error(w, "exec-stream: reading request: "+err.Error(), http.StatusBadRequest)
			return
		}
		var req ExecStreamReq
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "exec-stream: decoding request: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.Name == "" {
			http.Error(w, "exec-stream: empty command name", http.StatusBadRequest)
			return
		}
		if len(req.Stdin) > execMaxStdinBytes {
			http.Error(w, fmt.Sprintf("exec-stream: stdin %d > max %d", len(req.Stdin), execMaxStdinBytes),
				http.StatusRequestEntityTooLarge)
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			// Not reachable with net/http's own ResponseWriter; a guard so a
			// wrapped writer degrades loudly rather than silently buffering.
			http.Error(w, "exec-stream: response writer cannot flush", http.StatusInternalServerError)
			return
		}

		framed := r.Header.Get("Accept") == execStreamMediaType

		timeout := time.Duration(req.TimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = execStreamDefaultTimeout
		}
		if timeout > execStreamMaxTimeout {
			timeout = execStreamMaxTimeout
		}

		// r.Context() ends when the client goes away, which kills the command. hostCtx adds host
		// shutdown.
		runCtx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		stopOnHost := make(chan struct{})
		defer close(stopOnHost)
		go func() {
			select {
			case <-hostCtx.Done():
				cancel()
			case <-stopOnHost:
			}
		}()

		// Declare the trailers BEFORE anything is written; net/http only
		// emits trailers it was told about here.
		w.Header().Set("Trailer", trailerExitCode+", "+trailerTimedOut+", "+
			trailerDurationMS+", "+trailerError)
		if framed {
			w.Header().Set("Content-Type", execStreamMediaType)
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		w.WriteHeader(http.StatusOK)
		// Flushing the headers now tells the client that the command is running before it has
		// output.
		flusher.Flush()

		start := time.Now()
		cmd := exec.CommandContext(runCtx, req.Name, req.Arg...) //nolint:gosec // intentional remote exec; gated by the dmsgpty whitelist
		cmd.Env = mergeEnv(user.envBase(envSnapshotForExec()), req.Env)
		// Setsid, as in the buffered path: SIGKILL on timeout then reaches
		// the whole process group rather than leaving orphans behind.
		cmd.SysProcAttr = execSysProcAttr()
		user.apply(cmd)
		if len(req.Stdin) > 0 {
			cmd.Stdin = bytes.NewReader(req.Stdin)
		}

		var mu sync.Mutex
		cmd.Stdout = execStreamWriter{mu: &mu, w: w, f: flusher, tag: execFrameStdout, framed: framed, gone: cancel}
		cmd.Stderr = execStreamWriter{mu: &mu, w: w, f: flusher, tag: execFrameStderr, framed: framed, gone: cancel}

		if framed {
			stopKA := make(chan struct{})
			kaDone := make(chan struct{})
			go func() {
				defer close(kaDone)
				keepaliveLoop(stopKA, &mu, w, flusher, cancel)
			}()
			// Wait for the keepalive loop to exit. The ResponseWriter is invalid once the handler
			// returns, and a late Flush would race net/http.
			defer func() {
				close(stopKA)
				<-kaDone
			}()
		}

		runErr := cmd.Run()

		exitCode, timedOut, errText := classifyExecResult(runCtx, runErr)
		mu.Lock()
		w.Header().Set(trailerExitCode, strconv.Itoa(exitCode))
		w.Header().Set(trailerTimedOut, strconv.FormatBool(timedOut))
		w.Header().Set(trailerDurationMS, strconv.FormatInt(time.Since(start).Milliseconds(), 10))
		if errText != "" {
			w.Header().Set(trailerError, errText)
		}
		mu.Unlock()
		log.WithField("cmd", req.Name).WithField("exit_code", exitCode).
			WithField("timed_out", timedOut).Debug("exec-stream: command ended.")
	})
}

// keepaliveLoop emits an empty frame every execStreamKeepalive to keep the client's dmsg
// read deadline from expiring.
func keepaliveLoop(stop <-chan struct{}, mu *sync.Mutex, w io.Writer, f http.Flusher, gone context.CancelFunc) {
	t := time.NewTicker(execStreamKeepalive)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			mu.Lock()
			err := writeExecFrame(w, execFrameKeepalive, nil)
			if err == nil {
				f.Flush()
			}
			mu.Unlock()
			if err != nil {
				// For an idle command the keepalive is the only writer, so it must cancel the command (see
				// execStreamWriter.gone).
				if gone != nil {
					gone()
				}
				return
			}
		}
	}
}

// classifyExecResult maps the cmd.Run result to the trailer fields, with os/exec exit codes
// (-1 on signal kill).
func classifyExecResult(runCtx context.Context, runErr error) (exitCode int, timedOut bool, errText string) {
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return -1, true, ""
	}
	if runErr == nil {
		return 0, false, ""
	}
	if ee, ok := errors.AsType[*exec.ExitError](runErr); ok {
		return ee.ExitCode(), false, ""
	}
	// A spawn failure — command not found, not executable. The exit code is
	// meaningless, so the reason has to travel as text.
	return -1, false, runErr.Error()
}
