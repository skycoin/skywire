// Package clirpc cmd/skywire-cli/commands/rpc/reconnect.go c4-vis-cli
package clirpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"

	rpc "github.com/0magnet/gobrpc"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ErrVisorGone is in the error of a Reconnector that could not reach the visor again.
var ErrVisorGone = errors.New("the connection to the visor is lost")

// ConnectionLost reports whether err, the error of a visor call, means that the
// connection has ended. It goes by type, as an answer can have "EOF" in its text.
func ConnectionLost(err error) bool {
	if err == nil || Refused(err) {
		return false
	}
	for _, end := range []error{ErrVisorGone, rpc.ErrShutdown, io.EOF, io.ErrUnexpectedEOF, io.ErrClosedPipe, net.ErrClosed} {
		if errors.Is(err, end) {
			return true
		}
	}
	_, ok := errors.AsType[*net.OpError](err)
	return ok
}

// Refused reports whether err is the answer of the visor to a call, rather
// than a failure to reach it. The type is not the one of net/rpc.
func Refused(err error) bool {
	_, ok := errors.AsType[rpc.ServerError](err)
	return ok
}

// Reconnector is a visor client that dials again when its connection ends.
type Reconnector struct {
	dial   func() (visorapi.API, error)
	mu     sync.Mutex
	client visorapi.API
}

// ReconnectorOpen connects as Client does.
func ReconnectorOpen(cmdFlags *pflag.FlagSet) (*Reconnector, error) {
	// Client puts --rpc <scheme>://<pk> back to the default address, so a
	// later dial would reach the local visor instead.
	via := Via
	if addr := AddrOfRun(); via == "" && strings.Contains(addr, "://") {
		via = strings.Replace(addr, "tp://", "skynet://", 1)
	}
	client, err := Client(cmdFlags)
	if err != nil {
		return nil, err
	}
	return NewReconnector(client, func() (visorapi.API, error) {
		if via != "" {
			return viaClient(cmdFlags, via, true)
		}
		return ClientQuiet(cmdFlags)
	}), nil
}

// NewReconnector takes over client, which it closes and replaces with one from dial.
func NewReconnector(client visorapi.API, dial func() (visorapi.API, error)) *Reconnector {
	return &Reconnector{client: client, dial: dial}
}

// Visor is the present client, for calls that need no second try.
func (r *Reconnector) Visor() visorapi.API {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.client
}

// Call runs f, and runs it again on a new connection when the old one ended.
func (r *Reconnector) Call(f func(visorapi.API) error) error {
	client := r.Visor()
	err := f(client)
	if !ConnectionLost(err) {
		return err
	}
	fresh, dialErr := r.redial(client)
	if dialErr != nil {
		return fmt.Errorf("%w: %w (no new connection: %w)", ErrVisorGone, err, dialErr)
	}
	if err = f(fresh); ConnectionLost(err) {
		return fmt.Errorf("%w: %w", ErrVisorGone, err)
	}
	return err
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
	return r.Visor().Close()
}

// LiveRender makes the refresh function of a live view that survives a restart
// of the visor. Use it instead of Client, which forgets a remote --rpc.
func LiveRender(cmdFlags *pflag.FlagSet, render func(visorapi.API) (string, error)) (func(context.Context) (string, error), error) {
	link, err := ReconnectorOpen(cmdFlags)
	if err != nil {
		return nil, err
	}
	return func(context.Context) (string, error) {
		var text string
		err := link.Call(func(visor visorapi.API) (err error) {
			text, err = render(visor)
			return err
		})
		return text, err
	}, nil
}
