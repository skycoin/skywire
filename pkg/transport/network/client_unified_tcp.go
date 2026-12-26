// Package network pkg/transport/network/client_unified_tcp.go c2-net-transport
//
// The unified transport port, TCP side. One cmux listener carries stcpr and WS, only when
// transport_port is set (docs/design/transport-port-unification.md).
package network

import (
	"fmt"
	"net"
	"sync/atomic"
)

// EnableUnifiedTCP binds the master listener on port (0 is a no-op). Call once before
// MakeClient, and close with CloseUnifiedTCP.
func (f *ClientFactory) EnableUnifiedTCP(port int) error {
	if port == 0 {
		return nil
	}
	return f.bindTCPDemux(port)
}

// EnableDefaultTCPDemux binds the default stcpr and WS cmux on the stcpr port (0 is random),
// so every visor accepts WS. stcpr always rides it.
func (f *ClientFactory) EnableDefaultTCPDemux(stcprPort int) error {
	if err := f.bindTCPDemux(stcprPort); err != nil {
		return err
	}
	f.tcpDefaultDemux = true
	return nil
}

// bindTCPDemux binds a TCP listener on :port (port 0 → random) and installs the
// stcpr+WS cmux over it.
func (f *ClientFactory) bindTCPDemux(port int) error {
	lis, err := f.sockets().Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return fmt.Errorf("tcp cmux (stcpr+ws) port %d: %w", port, err)
	}
	d := newTCPDemux(lis, f.ShareTCPWithDmsgServer)
	f.tcpDemux = d
	f.stcprSharedListener = newLeasedListener(d.STCPR())
	f.wsSharedListener = newLeasedListener(d.WS())
	f.dmsgSharedListener = d.DMSG()
	// Allocate BEFORE any MakeClient call, so every copy of this factory shares
	// the one the WS listener reads. See ClientFactory.dmsgWSHandler.
	f.dmsgWSHandler = new(atomic.Value)
	return nil
}

// CloseUnifiedTCP closes the master TCP listener + cmux demux, if enabled.
func (f *ClientFactory) CloseUnifiedTCP() error {
	if d, ok := f.tcpDemux.(*tcpDemux); ok && d != nil {
		return d.Close()
	}
	return nil
}

// stcprSharedListenerFor returns the shared stcpr listener when stcpr_port is 0, else nil for
// per-type binding.
func (f *ClientFactory) stcprSharedListenerFor(perTypePort int) *leasedListener {
	// Default demux (phase 2): the cmux IS bound on the stcpr port, so stcpr
	// always rides it — there's no master port to break out of.
	if f.tcpDefaultDemux {
		return f.stcprSharedListener
	}
	// Explicit transport_port master: a non-zero stcpr_port breaks stcpr out onto
	// its own dedicated socket.
	if perTypePort != 0 {
		return nil
	}
	return f.stcprSharedListener
}

// DmsgSharedListener returns the dmsg server's cmux branch, or nil when the port is not
// shared. Its Addr is the master listener's.
func (f *ClientFactory) DmsgSharedListener() net.Listener { return f.dmsgSharedListener }

// SetDmsgWSHandler routes dmsg-over-WebSocket to h, typed `any` to keep net/http out. It is
// read per request, so ordering does not matter.
func (f *ClientFactory) SetDmsgWSHandler(h any) {
	if f == nil || h == nil || f.dmsgWSHandler == nil {
		return
	}
	f.dmsgWSHandler.Store(h)
}
