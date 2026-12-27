// Package clirpc cmd/skywire-cli/commands/rpc/reconnect.go c4-vis-cli
package clirpc

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/rpc"
	"strings"
	"sync"

	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ConnectionLost reports whether err means that the connection to the visor
// has ended, as it does when the visor restarts.
func ConnectionLost(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, rpc.ErrShutdown) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	// An error sent by the visor arrives as text only.
	s := err.Error()
	return strings.Contains(s, "connection is shut down") || strings.Contains(s, "broken pipe") ||
		strings.Contains(s, "connection reset") || strings.Contains(s, "EOF")
}

// Reconnector is a client that dials the visor again when its connection ends.
type Reconnector struct {
	dial   func() (visorapi.API, error)
	mu     sync.Mutex
	client visorapi.API
}

// NewReconnector takes over client, which it closes and replaces.
func NewReconnector(flags *pflag.FlagSet, client visorapi.API) *Reconnector {
	return &Reconnector{client: client, dial: func() (visorapi.API, error) { return ClientQuiet(flags) }}
}

// Call runs f, and runs it again on a new connection when the old one ended.
func (r *Reconnector) Call(f func(visorapi.API) error) error {
	r.mu.Lock()
	client := r.client
	r.mu.Unlock()
	err := f(client)
	if !ConnectionLost(err) {
		return err
	}
	fresh, dialErr := r.redial(client)
	if dialErr != nil {
		return fmt.Errorf("%w (no new connection: %w)", err, dialErr)
	}
	return f(fresh)
}

// redial replaces lost, unless another caller has done so already.
func (r *Reconnector) redial(lost visorapi.API) (visorapi.API, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != lost {
		return r.client, nil
	}
	fresh, err := r.dial()
	if err != nil {
		return nil, err
	}
	_ = lost.Close() //nolint:errcheck
	r.client = fresh
	return fresh, nil
}

// Close closes the present connection.
func (r *Reconnector) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.client.Close()
}
