// Package vpn pkg/vpn/share.go c3-app-vpn
//
// Hotspot sharing. Tethered traffic bypasses VpnService, so a netstack with the client's
// address joins the tunnel, its replies told apart by port. Never uses the uplink.
package vpn

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	"github.com/armon/go-socks5"

	"github.com/skycoin/skywire/pkg/proxyfront"
)

const (
	// shareFirstPort is the bottom of the netstack's ephemeral range, above the 32768-60999
	// that Linux and Android hand out.
	shareFirstPort = 61000
	shareLastPort  = 65535

	// shareDefaultDNS resolves shared names when vpn-client has no --dns: the
	// resolver the phone's own interface falls back to as well.
	shareDefaultDNS = "1.1.1.1"
)

var (
	errShareNoTunnel = errors.New("vpn: the tunnel is not up; shared connections wait for it")
	errShareLocal    = errors.New("vpn: shared connections cannot reach this device's own addresses")
)

// shareSession is a tunnel session as sharing sees it. The netstack is built by the first
// shared connection, so other sessions pay only the port check in [shareDemux].
type shareSession struct {
	ip   [4]byte
	send func([]byte) (int, error)

	mu     sync.Mutex
	closed bool
	stack  atomic.Pointer[netstackTUN]
}

func newShareSession(ip netip.Addr, send func([]byte) (int, error)) *shareSession {
	s := &shareSession{send: send}
	s.ip = ip.Unmap().As4()
	return s
}

// netstack returns the session's stack, building it on first use.
func (s *shareSession) netstack() (*netstackTUN, error) {
	if st := s.stack.Load(); st != nil {
		return st, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil, errShareNoTunnel
	}
	if st := s.stack.Load(); st != nil {
		return st, nil
	}

	st, err := newNetstackTUN()
	if err != nil {
		return nil, err
	}
	if err := st.stack.SetPortRange(shareFirstPort, shareLastPort); err != nil {
		_ = st.Close() //nolint:errcheck
		return nil, fmt.Errorf("vpn: share netstack port range: %s", err)
	}
	if err := st.configure(netip.AddrFrom4(s.ip).String() + TUNNetmaskCIDR); err != nil {
		_ = st.Close() //nolint:errcheck
		return nil, err
	}
	go s.pump(st)
	s.stack.Store(st)

	return st, nil
}

// pump carries the netstack's outbound packets to the server until the stack
// closes. A failed send ends it: the conn is gone, and the session with it.
func (s *shareSession) pump(st *netstackTUN) {
	buf := make([]byte, TUNMTU+4)
	for {
		n, err := st.Read(buf)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			continue
		}
		if _, err := s.send(buf[:n]); err != nil {
			return
		}
	}
}

// close tears the stack down, and with it every shared connection of the
// session. Later dials are refused rather than building a new stack.
func (s *shareSession) close() {
	s.mu.Lock()
	s.closed = true
	st := s.stack.Swap(nil)
	s.mu.Unlock()

	if st != nil {
		_ = st.Close() //nolint:errcheck
	}
}

// shareDemux is the conn-to-TUN writer while sharing. Each Write is one server packet, sent
// to the netstack if it is a reply to it.
type shareDemux struct {
	tun  io.Writer
	sess *shareSession
}

func (d shareDemux) Write(p []byte) (int, error) {
	if st := d.sess.stack.Load(); st != nil && isSharedPacket(p, d.sess.ip) {
		return st.Write(p)
	}
	return d.tun.Write(p)
}

// isSharedPacket reports whether p is IPv4 TCP or UDP to ip on a netstack port. Later
// fragments have no port and go to the kernel.
func isSharedPacket(p []byte, ip [4]byte) bool {
	if len(p) < 20 || p[0]>>4 != 4 {
		return false
	}
	ihl := int(p[0]&0x0f) * 4
	if ihl < 20 || len(p) < ihl+4 {
		return false
	}
	if [4]byte(p[16:20]) != ip {
		return false
	}
	if binary.BigEndian.Uint16(p[6:8])&0x1fff != 0 {
		return false
	}
	if proto := p[9]; proto != 6 && proto != 17 {
		return false
	}
	return binary.BigEndian.Uint16(p[ihl+2:ihl+4]) >= shareFirstPort
}

// lockedWriter serializes whole-packet writes: the kernel's packets and the
// netstack's share one conn, and a frame must go out in one piece.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// shareDial opens a connection through the tunnel for a shared client.
func (c *Client) shareDial(ctx context.Context, network, address string) (net.Conn, error) {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, fmt.Errorf("vpn: shared dial wants ip:port, got %q: %w", address, err)
	}
	if a := ap.Addr().Unmap(); a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() {
		return nil, errShareLocal
	}
	sess := c.share.Load()
	if sess == nil {
		return nil, errShareNoTunnel
	}
	st, err := sess.netstack()
	if err != nil {
		return nil, err
	}
	return st.dial(ctx, network, netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String())
}

// shareResolver resolves shared clients' names through the tunnel, at the
// resolver vpn-client was given (--dns) or the phone's default.
func (c *Client) shareResolver() *net.Resolver {
	dns := shareDefaultDNS
	if ip := net.ParseIP(c.cfg.DNSAddr); ip != nil && ip.To4() != nil {
		dns = ip.String()
	}
	server := net.JoinHostPort(dns, "53")
	return &net.Resolver{
		PreferGo: true,
		// The address is the one in the host's resolv.conf, if any. The network is honored, so a
		// truncated answer still retries over TCP.
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return c.shareDial(ctx, network, server)
		},
	}
}

// shareNames is the SOCKS5 server's view of [Client.shareResolver]. The tunnel
// is IPv4, so only A records are asked for.
type shareNames struct{ r *net.Resolver }

func (n shareNames) Resolve(ctx context.Context, name string) (context.Context, net.IP, error) {
	ips, err := n.r.LookupNetIP(ctx, "ip4", name)
	if err != nil {
		return ctx, nil, err
	}
	if len(ips) == 0 {
		return ctx, nil, fmt.Errorf("vpn: no IPv4 address for %s", name)
	}
	return ctx, net.IP(ips[0].Unmap().AsSlice()), nil
}

// serveShared serves SOCKS5 and HTTP proxy clients on l through the tunnel, one goroutine
// each, until l closes.
func (c *Client) serveShared(l net.Listener) error {
	names := shareNames{r: c.shareResolver()}
	srv, err := socks5.New(&socks5.Config{
		Resolver: names,
		Dial:     c.shareDial,
		Logger:   log.New(io.Discard, "", 0),
	})
	if err != nil {
		return err
	}
	httpDial := proxyfront.SOCKSDial(names, c.shareDial)
	return srv.Serve(proxyfront.Split(l, func(conn net.Conn) {
		proxyfront.ServeHTTP(context.Background(), conn, httpDial)
	}))
}
