//go:build !windows

// Package pty pkg/pty/exec_http_client_test.go c3-vis-pty
// Client half of the streaming exec subsystem, for its tests. See exec_http.go.
package pty

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// execStreamHostHeader is a placeholder that http.Request.Write requires.
const execStreamHostHeader = "dmsgpty"

// ExecStreamResult is CommandExecResult without the output, which already went
// to the writers.
type ExecStreamResult struct {
	ExitCode   int
	TimedOut   bool
	DurationMS int64
	Err        string
}

// runExecStream sends one request over a dispatched conn, splits the framed body
// into stdout and stderr as it arrives, then reads the trailers.
func runExecStream(ctx context.Context, conn io.ReadWriter, req ExecStreamReq, stdout, stderr io.Writer) (*ExecStreamResult, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("exec-stream: encoding request: %w", err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+execStreamHostHeader+execHTTPPath, bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("exec-stream: building request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", execStreamMediaType)
	hreq.ContentLength = int64(len(b))
	if err := hreq.Write(conn); err != nil {
		return nil, fmt.Errorf("exec-stream: sending request: %w", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, hreq)
	if err != nil {
		return nil, fmt.Errorf("exec-stream: reading response: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		// Every refusal before the stream lands here with a readable reason.
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096)) //nolint:errcheck
		return nil, fmt.Errorf("exec-stream: host refused: %s: %s",
			resp.Status, strings.TrimSpace(string(msg)))
	}
	if ct := resp.Header.Get("Content-Type"); ct != execStreamMediaType {
		return nil, fmt.Errorf("exec-stream: host answered with %q, not the framed stream — older binary?", ct)
	}

	if err := demuxExecStream(resp.Body, stdout, stderr); err != nil {
		return nil, err
	}
	return execStreamTrailer(resp)
}

// demuxExecStream reads framed records from the body until it ends cleanly,
// routing each to the matching writer.
func demuxExecStream(body io.Reader, stdout, stderr io.Writer) error {
	var hdr [execStreamFrameHdr]byte
	for {
		if _, err := io.ReadFull(body, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				// A clean end at a frame boundary: the body is complete and
				// the trailers are now readable.
				return nil
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return errors.New("exec-stream: stream ended mid-frame")
			}
			return err
		}
		n := binary.BigEndian.Uint32(hdr[1:])
		if n > execStreamMaxFrame {
			return fmt.Errorf("exec-stream: frame %d > max %d", n, execStreamMaxFrame)
		}
		var w io.Writer
		switch hdr[0] {
		case execFrameKeepalive:
			// Sent only to keep the dmsg stream's read deadline extended
			// through a quiet command; carries nothing.
		case execFrameStdout:
			w = stdout
		case execFrameStderr:
			w = stderr
		default:
			return fmt.Errorf("exec-stream: unknown frame tag %d", hdr[0])
		}
		if n == 0 {
			continue
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(body, buf); err != nil {
			return fmt.Errorf("exec-stream: reading frame payload: %w", err)
		}
		if w == nil {
			continue
		}
		if _, err := w.Write(buf); err != nil {
			return err
		}
	}
}

// execStreamTrailer turns the trailers into a result. They are only there once
// the body has been read to EOF.
func execStreamTrailer(resp *http.Response) (*ExecStreamResult, error) {
	code := resp.Trailer.Get(trailerExitCode)
	if code == "" {
		// The host or the connection died before the exit status came.
		return nil, errors.New("exec-stream: stream ended before the command reported an exit code")
	}
	exit, err := strconv.Atoi(code)
	if err != nil {
		return nil, fmt.Errorf("exec-stream: malformed %s trailer %q: %w", trailerExitCode, code, err)
	}
	res := &ExecStreamResult{
		ExitCode: exit,
		TimedOut: resp.Trailer.Get(trailerTimedOut) == "true",
		Err:      resp.Trailer.Get(trailerError),
	}
	if d := resp.Trailer.Get(trailerDurationMS); d != "" {
		res.DurationMS, _ = strconv.ParseInt(d, 10, 64) //nolint:errcheck // advisory; a bad value is not worth failing the run over
	}
	return res, nil
}

// openExecStreamSubsystem performs the dmsgpty mux handshake. "invalid request"
// means the host is too old to have ExecStreamURI.
func openExecStreamSubsystem(conn net.Conn) error {
	if err := writeRequest(conn, ExecStreamURI); err != nil {
		return err
	}
	if err := readResponse(conn); err != nil {
		return fmt.Errorf("remote dmsgpty-host has no exec-stream subsystem (older binary?): %w", err)
	}
	return nil
}
