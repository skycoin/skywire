// Package vpn pkg/vpn/server_host.go c3-app-vpn
package vpn

import (
	"fmt"
	"net"
	"slices"
	"time"
)

// serverCloseTimeout bounds how long Close waits for the sessions to end.
const serverCloseTimeout = 5 * time.Second

// hostSetup turns on forwarding and NAT. It keeps how to undo each change, and
// holds hostMx throughout, so a Close meanwhile finds all of them.
func (s *Server) hostSetup() error {
	s.hostMx.Lock()
	defer s.hostMx.Unlock()
	if s.closed() {
		return net.ErrClosed
	}

	if err := EnableIPv4Forwarding(s.log); err != nil {
		return fmt.Errorf("error enabling IPv4 forwarding: %w", err)
	}
	s.log.Info("Set IPv4 forwarding = 1")
	s.hostUndo = append(s.hostUndo, func() {
		if err := SetIPv4ForwardingValue(s.log, s.ipv4ForwardingVal); err != nil {
			s.log.WithError(err).Error("Error reverting IPv4 forwarding")
			return
		}
		s.log.Infof("Set IPv4 forwarding = %s", s.ipv4ForwardingVal)
	})

	added, err := EnableIPMasquerading(s.log, s.defaultNetworkInterface)
	if err != nil {
		return fmt.Errorf("error enabling IP masquerading for %s: %w", s.defaultNetworkInterface, err)
	}
	s.log.Info("Enabled IP masquerading")
	if added {
		s.hostUndo = append(s.hostUndo, func() {
			if err := DisableIPMasquerading(s.log, s.defaultNetworkInterface); err != nil {
				s.log.WithError(err).Errorf("Error disabling IP masquerading for %s", s.defaultNetworkInterface)
				return
			}
			s.log.Infof("Disabled IP masquerading for %s", s.defaultNetworkInterface)
		})
	}

	if err := SetIPTablesForwardAcceptPolicy(); err != nil {
		return fmt.Errorf("error setting iptables forward policy to ACCEPT: %w", err)
	}
	s.log.Info("Set iptables forward policy to ACCEPT")
	s.hostUndo = append(s.hostUndo, func() {
		if err := SetIPTablesForwardPolicy(s.iptablesForwardPolicy); err != nil {
			s.log.WithError(err).Errorf("Error restoring iptables forward policy to %s", s.iptablesForwardPolicy)
			return
		}
		s.log.Infof("Restored iptables forward policy to %s", s.iptablesForwardPolicy)
	})
	return nil
}

// hostRestore undoes what hostSetup changed, the last change first and each once.
func (s *Server) hostRestore() {
	s.hostMx.Lock()
	defer s.hostMx.Unlock()
	for _, undo := range slices.Backward(s.hostUndo) {
		undo()
	}
	s.hostUndo = nil
}

// sessionAdd registers conn for Close, and reports false once the server closed.
func (s *Server) sessionAdd(conn net.Conn) bool {
	s.lisMx.Lock()
	defer s.lisMx.Unlock()
	if s.closed() {
		return false
	}
	s.sessions[conn] = struct{}{}
	s.sessionsWg.Add(1)
	return true
}

func (s *Server) sessionRemove(conn net.Conn) {
	s.lisMx.Lock()
	delete(s.sessions, conn)
	s.lisMx.Unlock()
	s.sessionsWg.Done()
}

// sessionsClose ends every session and waits for the rules of each to go.
func (s *Server) sessionsClose() {
	s.lisMx.Lock()
	for conn := range s.sessions {
		_ = conn.Close() //nolint:errcheck
	}
	s.lisMx.Unlock()
	done := make(chan struct{})
	go func() {
		s.sessionsWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(serverCloseTimeout):
		s.log.Warn("Some VPN sessions did not end in time")
	}
}

func (s *Server) closed() bool {
	select {
	case <-s.closeC:
		return true
	default:
		return false
	}
}
