// Package pty pkg/pty/host_mux.go c3-vis-pty
package pty

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strings"

	rpc "github.com/0magnet/gobrpc"
)

type muxEntry struct {
	pat string
	// Exactly one of fn or connFn is set. fn is net/rpc dispatch and connFn owns the raw conn.
	fn     handleFunc
	connFn connHandleFunc
}

type hostMux struct {
	entries []muxEntry
	// connAdmit, when set, runs before a raw-conn handler is accepted, so a
	// refusal reaches the client as an error rather than a closed stream.
	connAdmit func(ctx context.Context, uri *url.URL) error
}

type handleFunc func(ctx context.Context, uri *url.URL, rpcS *rpc.Server) error

// connHandleFunc is the raw conn handler for subsystems without net/rpc. It owns the conn
// after the mux sends the accept response.
type connHandleFunc func(ctx context.Context, uri *url.URL, conn net.Conn) error

func (h *hostMux) Handle(pattern string, fn handleFunc) error {
	pattern = strings.TrimPrefix(pattern, "/")
	if _, err := path.Match(pattern, ""); err != nil {
		return fmt.Errorf("invalid mux pattern %q: %w", pattern, err)
	}
	h.entries = append(h.entries, muxEntry{
		pat: pattern,
		fn:  fn,
	})
	return nil
}

// HandleConn registers a raw conn handler for pattern.
func (h *hostMux) HandleConn(pattern string, fn connHandleFunc) error {
	pattern = strings.TrimPrefix(pattern, "/")
	if _, err := path.Match(pattern, ""); err != nil {
		return fmt.Errorf("invalid mux pattern %q: %w", pattern, err)
	}
	h.entries = append(h.entries, muxEntry{
		pat:    pattern,
		connFn: fn,
	})
	return nil
}

func (h *hostMux) ServeConn(ctx context.Context, conn net.Conn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		<-ctx.Done()
		_ = conn.Close() //nolint:errcheck
	}()

	uri, err := readRequest(conn)
	if err != nil {
		return writeResponse(conn, err)
	}
	for _, entry := range h.entries {
		ok, err := path.Match(entry.pat, uri.EscapedPath())
		if err != nil {
			return fmt.Errorf("path match error for pattern %q: %w", entry.pat, err)
		}
		if !ok {
			continue
		}
		if entry.connFn != nil {
			if h.connAdmit != nil {
				if err := h.connAdmit(ctx, uri); err != nil {
					return writeResponse(conn, err)
				}
			}
			if err := writeResponse(conn, nil); err != nil {
				return err
			}
			return entry.connFn(ctx, uri, conn)
		}
		rpcS := rpc.NewServer()
		if err := entry.fn(ctx, uri, rpcS); err != nil {
			_ = writeResponse(conn, err) //nolint:errcheck
			return err
		}
		if err := writeResponse(conn, nil); err != nil {
			return err
		}
		rpcS.ServeConn(conn)
		return nil
	}
	return writeResponse(conn, errors.New("invalid request"))
}
