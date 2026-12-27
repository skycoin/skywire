// Package clirpc cmd/skywire-cli/commands/rpc/session.go c4-vis-cli
package clirpc

import (
	"context"
	"errors"
	"io"
	"strings"

	rpc "github.com/0magnet/gobrpc"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// VisorSession is a visor client for a command that keeps running. It dials
// again when the connection is lost. It is not safe for concurrent calls.
type VisorSession struct {
	client visorapi.API
	dial   func() (visorapi.API, error)
}

// VisorSessionOpen connects as Client does.
func VisorSessionOpen(cmdFlags *pflag.FlagSet) (*VisorSession, error) {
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
	return &VisorSession{client: client, dial: func() (visorapi.API, error) {
		if via != "" {
			return viaClient(cmdFlags, via, true)
		}
		return ClientQuiet(cmdFlags)
	}}, nil
}

// Call runs fn with the current client. When fn reports a lost connection the
// next Call uses a new one, and the error is returned as it is.
func (s *VisorSession) Call(fn func(visorapi.API) error) error {
	err := fn(s.client)
	if !connectionLost(err) {
		return err
	}
	client, dialErr := s.dial()
	if dialErr != nil {
		return err
	}
	if old, ok := s.client.(io.Closer); ok {
		_ = old.Close() //nolint:errcheck // it is broken already
	}
	s.client = client
	return err
}

// LiveRender makes the refresh function of a live view that survives a restart
// of the visor. Use it instead of Client, which forgets a remote --rpc.
func LiveRender(cmdFlags *pflag.FlagSet, render func(visorapi.API) (string, error)) (func(context.Context) (string, error), error) {
	session, err := VisorSessionOpen(cmdFlags)
	if err != nil {
		return nil, err
	}
	return func(context.Context) (string, error) {
		var text string
		err := session.Call(func(visor visorapi.API) (err error) {
			text, err = render(visor)
			return err
		})
		return text, err
	}, nil
}

// connectionLost reports whether err means that the RPC connection is gone. A
// timeout alone does not, the client closes the connection after three.
func connectionLost(err error) bool {
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return !Refused(err)
}

// Refused reports whether err is the answer of the visor to a call, rather
// than a failure to reach it. The type is not the one of net/rpc.
func Refused(err error) bool {
	_, ok := errors.AsType[rpc.ServerError](err)
	return ok
}
