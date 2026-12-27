// Package skysocksc cmd/skywire-cli/commands/proxy/testargs.go c4-vis-cli
package skysocksc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// errTestEnded refuses calls of a test that is being cleaned up.
var errTestEnded = errors.New("test ended")

// proxyTestSession holds the visor connection of one `proxy test` and undoes
// what the test changed on the visor when it ends, however it ends.
type proxyTestSession struct {
	cmd  *cobra.Command
	rpc  *clirpc.Reconnector
	mu   sync.Mutex // one call at a time, to not overwhelm the visor
	undo []func(visorapi.API) error
	over bool
	done chan struct{}
}

// newProxyTestSession takes over rpcClient and watches for ctrl+c, which is how
// a long test usually ends.
func newProxyTestSession(cmd *cobra.Command, rpcClient visorapi.API) *proxyTestSession {
	s := &proxyTestSession{cmd: cmd, rpc: clirpc.NewReconnector(cmd.Flags(), rpcClient), done: make(chan struct{})}
	sigCtx, sigCancel := cmdutil.SignalContext(context.Background(), logging.Discard())
	go func() {
		defer sigCancel()
		select {
		case <-s.done:
		case <-sigCtx.Done():
			s.end()
			cmdutil.Eprintln("\nInterrupted; the visor's settings are restored.")
			cmdutil.Exit(1)
		}
	}()
	return s
}

// call runs f on the present connection, one call at a time.
func (s *proxyTestSession) call(f func(visorapi.API) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return errTestEnded
	}
	return s.rpc.Call(f)
}

// change is call for a change of the visor, which undo takes back at the end.
func (s *proxyTestSession) change(do, undo func(visorapi.API) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return errTestEnded
	}
	err := s.rpc.Call(do)
	// A lost answer does not say whether the visor made the change.
	if err == nil || clirpc.ConnectionLost(err) {
		s.undo = append(s.undo, undo)
	}
	return err
}

// end undoes the changes, newest first. Later calls do nothing.
func (s *proxyTestSession) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return
	}
	s.over = true
	close(s.done)
	for _, undo := range slices.Backward(s.undo) {
		if err := s.rpc.Call(undo); err != nil {
			cmdutil.Eprintf("Warning: %v\n", err)
		}
	}
	_ = s.rpc.Close() //nolint:errcheck
}

// fatal ends the test, then the command. PrintFatalError does not return.
func (s *proxyTestSession) fatal(err error) {
	s.end()
	internal.PrintFatalError(s.cmd.Flags(), err)
}

// limitRoutes sets the visor's route limits for the time of the test.
func (s *proxyTestSession) limitRoutes(existingOnly, localRoutes bool) error {
	if !existingOnly && !localRoutes {
		return nil
	}
	var before visorapi.RouterSettings
	err := s.call(func(c visorapi.API) (err error) {
		before, err = c.GetRouterSettings()
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to read the route settings: %w", err)
	}
	limit := func(name string, set func(visorapi.API, bool) error) error {
		return s.change(func(c visorapi.API) error { return set(c, true) }, func(c visorapi.API) error {
			if err := set(c, false); err != nil {
				return fmt.Errorf("could not turn off %s: %w", name, err)
			}
			return nil
		})
	}
	if existingOnly && !before.ExistingTPOnly {
		if err := limit("existing transport only mode", visorapi.API.SetExistingTPOnly); err != nil {
			return fmt.Errorf("failed to set existing transport only mode: %w", err)
		}
	}
	if localRoutes && !before.ForceLocalRoutes {
		if err := limit("local routes mode", visorapi.API.SetForceLocalRoutes); err != nil {
			return fmt.Errorf("failed to set force local routes mode: %w", err)
		}
	}
	return nil
}

// borrowApp stops the user's own client for the test. At the end it gets its
// exact arguments back, in order, and runs again if it ran before.
func (s *proxyTestSession) borrowApp(name string) error {
	var args []string
	running := false
	err := s.call(func(c visorapi.API) error {
		state, err := c.App(name)
		if err != nil {
			return err
		}
		args, running = slices.Clone(state.Args), state.Status == appserver.AppStatusRunning
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read the settings of %s: %w", name, err)
	}
	stop := func(c visorapi.API) error {
		if err := c.StopApp(name); clirpc.ConnectionLost(err) {
			return err
		}
		return nil // it was not running
	}
	return s.change(stop, func(c visorapi.API) error {
		if err := stop(c); err != nil {
			return fmt.Errorf("could not stop %s: %w", name, err)
		}
		if err := c.SetAppArgs(name, args); err != nil {
			return fmt.Errorf("could not restore %s arguments %v: %w", name, args, err)
		}
		if !running {
			return nil
		}
		if err := c.StartApp(name); err != nil {
			return fmt.Errorf("could not restart %s: %w", name, err)
		}
		return nil
	})
}

// addTestApp registers a client that exists only for the test.
func (s *proxyTestSession) addTestApp(name, binary string) error {
	return s.change(func(c visorapi.API) error {
		// An interrupted test of an older version may have left it.
		if _, err := c.App(name); err == nil {
			return nil
		}
		return c.AddApp(name, binary)
	}, func(c visorapi.API) error {
		if err := c.DeleteApp(name); err != nil {
			return fmt.Errorf("could not delete %s: %w", name, err)
		}
		return nil
	})
}
