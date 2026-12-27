// Package visor pkg/visor/raw_tcp_saved.go c3-vis-core
//
// Saves mapped remote ports (ConnectRawTCP) so they reopen after a restart.
package visor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// rawTCPForward is one remote port mapped to a local one.
type rawTCPForward struct {
	Network    string        `json:"network"`
	RemotePK   cipher.PubKey `json:"remote_pk"`
	RemotePort int           `json:"remote_port"`
	LocalPort  int           `json:"local_port"`
	// LocalOnly is false in an entry of an older version, which was shared with the network.
	LocalOnly bool `json:"local_only,omitempty"`
}

// rawTCPForwardsSaved is the forwards of the file at path, by local port. A
// nil one saves nothing.
type rawTCPForwardsSaved struct {
	mu       sync.Mutex
	path     string
	forwards map[int]rawTCPForward
}

// rawTCPForwardsLoad reads the file at path, which need not exist.
func rawTCPForwardsLoad(path string) (*rawTCPForwardsSaved, error) {
	s := &rawTCPForwardsSaved{path: path, forwards: make(map[int]rawTCPForward)}
	data, err := os.ReadFile(path) //nolint:gosec // the visor's own directory
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	var list []rawTCPForward
	if err := json.Unmarshal(data, &list); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	for _, f := range list {
		s.forwards[f.LocalPort] = f
	}
	return s, nil
}

// list is the forwards, sorted by local port.
func (s *rawTCPForwardsSaved) list() []rawTCPForward {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sorted()
}

func (s *rawTCPForwardsSaved) sorted() []rawTCPForward {
	list := make([]rawTCPForward, 0, len(s.forwards))
	for _, port := range slices.Sorted(maps.Keys(s.forwards)) {
		list = append(list, s.forwards[port])
	}
	return list
}

// add saves f, in place of an earlier one on its local port.
func (s *rawTCPForwardsSaved) add(f rawTCPForward) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forwards[f.LocalPort] = f
	return s.write()
}

// remove forgets the forward on localPort.
func (s *rawTCPForwardsSaved) remove(localPort int) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.forwards[localPort]; !ok {
		return nil
	}
	delete(s.forwards, localPort)
	return s.write()
}

func (s *rawTCPForwardsSaved) write() error {
	data, err := json.MarshalIndent(s.sorted(), "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o600)
}

// initRawTCPForwards opens the local ports of the saved forwards. The remote
// is dialed when something connects, so it need not be up yet.
func initRawTCPForwards(_ context.Context, v *Visor, log *logging.Logger) error {
	for _, f := range v.rawTCPForwards.list() {
		log := log.WithField("local_port", f.LocalPort).WithField("remote_pk", f.RemotePK).WithField("remote_port", f.RemotePort)
		if err := v.rawTCPForwardOpen(f); err != nil {
			log.WithError(err).Warn("Failed to open a saved forward to a remote port")
			continue
		}
		log.Info("Opened a saved forward to a remote port")
	}
	// An in-process restart opens them again, so their ports must be free by then.
	v.pushCloseStack("raw_tcp_forwards", rawTCPForwardsClose)
	return nil
}

func (v *Visor) rawTCPForwardOpen(f rawTCPForward) error {
	dial, err := v.rawTCPDialer(f.Network, f.RemotePK, f.RemotePort)
	if err != nil {
		return err
	}
	forwardConn, err := appnet.NewRawTCPForwardConn(v.log, f.Network, nil, dial, f.RemotePort, f.LocalPort, !f.LocalOnly)
	if err != nil {
		return err
	}
	forwardConn.Serve()
	return nil
}

// rawTCPForwardsClose closes every forward and leaves the saved ones saved.
func rawTCPForwardsClose() error {
	var errs []error
	for _, f := range appnet.GetAllRawTCPForwardConns() {
		errs = append(errs, f.Close())
	}
	return errors.Join(errs...)
}
