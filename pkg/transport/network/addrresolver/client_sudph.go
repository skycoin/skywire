// Package addrresolver pkg/transport/network/addrresolver/client_sudph.go c2-net-transport
//
// SUDPH pulls in pfilter, quic-go and kcp-go, which browsers cannot use, so it is excluded
// from js/wasm. Callers type-assert to SUDPHBinder.
package addrresolver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	kcp "github.com/0magnet/kcp-go/v5"
	"github.com/AudriusButkevicius/pfilter"

	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/transport/network/packetfilter"
)

// SUDPHBinder is APIClient plus BindSUDPH, which keeps the pfilter type off the browser
// APIClient.
type SUDPHBinder interface {
	APIClient
	BindSUDPH(filter *pfilter.PacketFilter, handshake Handshake) (<-chan RemoteVisor, error)
}

func (c *httpClient) BindSUDPH(filter *pfilter.PacketFilter, hs Handshake) (<-chan RemoteVisor, error) {
	if c.bindOff.Load() {
		return nil, ErrBindingDisabled
	}
	log := c.log.WithField("func", "httpClient.BindSUDPH")
	if !c.isReady() {
		log.Debug("BindSUDPH: Address resolver is not ready yet, waiting...")
		if err := c.waitReady(context.Background()); err != nil {
			return nil, err
		}
		log.Debug("BindSUDPH: Address resolver became ready, binding")
	}

	// First connect must succeed for the caller to consider SUDPH initialized;
	// surface dial / handshake / register failure synchronously.
	arConn, localAddresses, err := c.connectSUDPH(filter, hs)
	if err != nil {
		c.sudphStats.connectFailed()
		return nil, err
	}
	c.sudphStats.opened()

	c.sudphArConnMu.Lock()
	c.sudphArConn = arConn
	c.sudphArConnMu.Unlock()
	c.sudphLocalAddr = localAddresses

	// addrCh survives reconnects and is closed only on shutdown, by serveSUDPHReconnect.
	addrCh := make(chan RemoteVisor, addrChSize)

	// One delBindSUDPH goroutine for the client's life sends the unbind packet on close.
	c.delBindSudphWg.Add(1)
	go c.delBindSUDPHLoop()

	go c.serveSUDPHReconnect(filter, hs, arConn, addrCh)

	return addrCh, nil
}

// connectSUDPH opens a new KCP session with AR and registers. It builds a new filter conn
// each time, as kcp closes the old one. The local UDP port is unchanged.
func (c *httpClient) connectSUDPH(filter *pfilter.PacketFilter, hs Handshake) (net.Conn, LocalAddresses, error) {
	if c.remoteUDPAddr == "" {
		// dmsg-only AR with no udp_address in /health. Surface a clear
		// reason so the visor log isn't a confusing UDP-resolve error.
		return nil, LocalAddresses{}, errors.New("AR has no UDP address (dmsg-only AR did not advertise udp_address in /health); SUDPH unavailable")
	}
	rAddr, err := net.ResolveUDPAddr("udp", c.remoteUDPAddr)
	if err != nil {
		return nil, LocalAddresses{}, err
	}

	// Replace any prior conn. Close is normally a no-op but avoids a leak.
	if c.sudphConn != nil {
		_ = c.sudphConn.Close() //nolint:errcheck,gosec
	}
	c.sudphConn = filter.NewConn(sudphPriority, packetfilter.NewAddressFilter(rAddr, c.mLog))

	_, localPort, err := net.SplitHostPort(c.sudphConn.LocalAddr().String())
	if err != nil {
		return nil, LocalAddresses{}, err
	}

	// kcp-go v5.6 batches IO on any conn with ReadMsgUDP, then needs a net.Conn,
	// which a pfilter conn is not. Hiding the extra methods keeps plain IO.
	kcpConn, err := kcp.NewConn(c.remoteUDPAddr, nil, 0, 0, struct{ net.PacketConn }{c.sudphConn})
	if err != nil {
		return nil, LocalAddresses{}, err
	}
	arConn, err := hs(kcpConn)
	if err != nil {
		kcpConn.Close() //nolint:errcheck,gosec
		return nil, LocalAddresses{}, err
	}

	localAddresses, err := c.sudphPayload(localPort)
	if err != nil {
		arConn.Close() //nolint:errcheck,gosec
		return nil, LocalAddresses{}, err
	}

	laData, err := json.Marshal(localAddresses)
	if err != nil {
		arConn.Close() //nolint:errcheck,gosec
		return nil, LocalAddresses{}, err
	}

	if _, err := arConn.Write(laData); err != nil {
		arConn.Close() //nolint:errcheck,gosec
		return nil, LocalAddresses{}, err
	}

	// Mirror to the CXO feed. AR treats SUDPH there as keepalive only, as it cannot see the NAT
	// mapped address, so this just refreshes the TTL.
	c.fireBindPublishHook("sudph", localAddresses)

	return arConn, localAddresses, nil
}

// serveSUDPHReconnect runs the loops and reconnects with backoff, keeping addrCh, or the
// visor would stay unreachable via SUDPH until restart.
func (c *httpClient) serveSUDPHReconnect(filter *pfilter.PacketFilter, hs Handshake, arConn net.Conn, addrCh chan<- RemoteVisor) {
	defer close(addrCh)

	backoff := sudphReconnectInitialBackoff
	for {
		c.serveSUDPHConn(arConn, addrCh)

		if c.isClosed() {
			return
		}

		c.log.Warn("SUDPH connection to address-resolver lost, reconnecting...")
		var newConn net.Conn
		var newLocalAddrs LocalAddresses
		for {
			select {
			case <-c.closed:
				return
			case <-time.After(backoff):
			}
			var err error
			newConn, newLocalAddrs, err = c.connectSUDPH(filter, hs)
			if err == nil {
				c.sudphStats.opened()
				break
			}
			c.sudphStats.connectFailed()
			c.log.WithError(err).Warn("SUDPH reconnect failed, will retry")
			backoff *= 2
			if backoff > sudphReconnectMaxBackoff {
				backoff = sudphReconnectMaxBackoff
			}
		}
		backoff = sudphReconnectInitialBackoff
		arConn = newConn
		c.sudphArConnMu.Lock()
		c.sudphArConn = arConn
		c.sudphArConnMu.Unlock()
		c.sudphLocalAddr = newLocalAddrs
		c.log.Info("SUDPH reconnected to address-resolver")
	}
}

// sudphPayload is the registration a SUDPH session sends, built from the
// current addresses and public IP.
func (c *httpClient) sudphPayload(port string) (LocalAddresses, error) {
	addresses, err := netutil.LocalAddresses()
	if err != nil {
		return LocalAddresses{}, err
	}
	return LocalAddresses{
		Addresses:  addresses,
		Port:       port,
		PublicIP:   c.LocalPublicIP(),
		PublicIPv6: c.localPublicIPv6Raw(),
	}, nil
}
