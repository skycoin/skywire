// Package vpn pkg/vpn/server.go c3-app-vpn
package vpn

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

// Server is a VPN server.
type Server struct {
	cfg                        ServerConfig
	log                        logging.FieldLogger
	lisMx                      sync.Mutex
	lis                        net.Listener
	serveOnce                  sync.Once
	ipGen                      *IPGenerator
	defaultNetworkInterface    string
	defaultNetworkInterfaceIPs []net.IP
	ipv4ForwardingVal          string
	iptablesForwardPolicy      string
	appCl                      *app.Client
	whitelist                  map[cipher.PubKey]struct{}
	useWL                      bool

	closeC     chan struct{}
	closeOnce  sync.Once
	sessions   map[net.Conn]struct{} // guarded by lisMx
	sessionsWg sync.WaitGroup
	hostMx     sync.Mutex
	hostUndo   []func() // guarded by hostMx
}

// NewServer creates VPN server instance.
func NewServer(cfg ServerConfig, appCl *app.Client) (*Server, error) {
	var defaultNetworkIfc string

	wlMap := make(map[cipher.PubKey]struct{})
	for _, pk := range cfg.Whitelist {
		wlMap[pk] = struct{}{}
	}

	s := &Server{
		cfg:       cfg,
		log:       cfg.Log,
		ipGen:     NewIPGenerator(),
		appCl:     appCl,
		whitelist: wlMap,
		useWL:     len(cfg.Whitelist) > 0,
		closeC:    make(chan struct{}),
		sessions:  make(map[net.Conn]struct{}),
	}
	if s.log == nil {
		s.log = logging.MustGetLogger("vpn_server")
	}

	if cfg.NetworkInterface != "" {
		// An explicitly configured interface (--netifc) always wins over
		// auto-detection. The operator knows which interface should carry egress,
		// and auto-detect can pick the wrong one when several default routes exist
		// (e.g. a VPN/overlay like Tailscale owning the default route).
		defaultNetworkIfc = cfg.NetworkInterface
	} else {
		defaultNetworkIfcs, err := netutil.DefaultNetworkInterface()
		if err != nil {
			return nil, fmt.Errorf("error getting default network interface: %w", err)
		}
		ifcs := strings.Split(defaultNetworkIfcs, "\n")
		defaultNetworkIfc = ifcs[0]
		if len(ifcs) > 1 {
			s.log.Warnf("Several default routes %v, using %s (lowest metric); set another via --netifc", ifcs, defaultNetworkIfc)
		}
	}

	s.log.Infof("Got default network interface: %s", defaultNetworkIfc)

	// The interface IPs are informational only (stored, not used for routing/NAT),
	// so a lookup failure must not stop the server — on Windows the interface may
	// be named in a form NetworkInterfaceIPs can't resolve (or be a placeholder
	// like the loopback used for tests), yet the server can still serve fine.
	defaultNetworkIfcIPs, err := netutil.NetworkInterfaceIPs(defaultNetworkIfc)
	if err != nil {
		s.log.WithError(err).Warnf("Could not get IPs of interface %s (non-fatal)", defaultNetworkIfc)
	}

	s.log.Infof("Got IPs of interface %s: %v", defaultNetworkIfc, defaultNetworkIfcIPs)

	ipv4ForwardingVal, err := GetIPv4ForwardingValue()
	if err != nil {
		return nil, fmt.Errorf("error getting IPv4 forwarding value: %w", err)
	}

	s.log.Infof("Old IPv4 forwarding value: %s", ipv4ForwardingVal)

	iptablesForwardPolicy, err := GetIPTablesForwardPolicy()
	if err != nil {
		return nil, fmt.Errorf("error getting iptables forward policy: %w", err)
	}

	s.log.Infof("Old iptables forward policy: %s", iptablesForwardPolicy)

	s.defaultNetworkInterface = defaultNetworkIfc
	s.defaultNetworkInterfaceIPs = defaultNetworkIfcIPs
	s.ipv4ForwardingVal = ipv4ForwardingVal
	s.iptablesForwardPolicy = iptablesForwardPolicy

	return s, nil
}

// Serve accepts connections from l until Close, and serves them.
func (s *Server) Serve(l net.Listener) error {
	serveErr := errors.New("already serving")
	s.serveOnce.Do(func() { serveErr = s.serve(l) })
	if serveErr != nil {
		s.setAppError(serveErr)
	}
	return serveErr
}

func (s *Server) serve(l net.Listener) error {
	s.setAppStatus(appserver.AppDetailedStatusStarting)
	defer s.hostRestore()
	if err := s.hostSetup(); err != nil {
		if s.closed() {
			_ = l.Close() //nolint:errcheck
			return nil
		}
		return err
	}

	s.lisMx.Lock()
	s.lis = l
	closed := s.closed()
	s.lisMx.Unlock()
	if closed {
		_ = l.Close() //nolint:errcheck
		return nil
	}
	s.setAppStatus(appserver.AppDetailedStatusRunning)

	backoff := acceptBackoffMin
	for {
		conn, err := l.Accept()
		if err != nil {
			// A wrapped listener may report its close as some other error.
			if errors.Is(err, net.ErrClosed) || s.closed() {
				return nil
			}
			s.log.WithError(err).Warnf("Failed to accept VPN client connection, trying again in %s", backoff)
			select {
			case <-s.closeC:
				return nil
			case <-time.After(backoff):
			}
			backoff = min(2*backoff, acceptBackoffMax)
			continue
		}
		backoff = acceptBackoffMin
		if !s.sessionAdd(conn) {
			s.closeConn(conn)
			return nil
		}
		go func() {
			defer s.sessionRemove(conn)
			s.serveConn(conn)
		}()
	}
}

const (
	acceptBackoffMin = 100 * time.Millisecond
	acceptBackoffMax = 5 * time.Second
)

// Close ends the sessions and puts the settings of the host back.
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.lisMx.Lock()
		close(s.closeC)
		if s.lis != nil {
			err = s.lis.Close()
		}
		s.lisMx.Unlock()
		s.sessionsClose()
		s.hostRestore()
	})
	return err
}

func (s *Server) closeConn(conn net.Conn) {
	if err := conn.Close(); err != nil {
		s.log.WithError(err).Warnf("Error closing client %s connection", conn.RemoteAddr())
	}
}

func (s *Server) serveConn(conn net.Conn) {
	defer s.closeConn(conn)

	// Check whitelist if enabled
	if s.useWL {
		remotePK, err := s.getRemotePK(conn)
		if err != nil {
			s.log.WithError(err).Warn("Failed to get remote PK, rejecting connection")
			return
		}

		if _, allowed := s.whitelist[remotePK]; !allowed {
			s.log.Warnf("Connection rejected: %s not in whitelist", remotePK.Hex())
			return
		}

		s.log.Infof("Whitelisted connection accepted from %s", remotePK.Hex())
	}

	var cHello ClientHello
	if err := ReadJSONWithTimeout(conn, &cHello, clientHelloTimeout); err != nil {
		s.log.WithError(err).Errorf("Error reading hello of client %s", conn.RemoteAddr())
		return
	}

	tun, err := newTUNDevice()
	if err != nil {
		s.log.WithError(err).Error("Error allocating TUN interface")
		s.sendServerErrHello(conn, HandshakeStatusInternalError)
		return
	}
	defer func() {
		if err := tun.Close(); err != nil {
			s.log.WithError(err).Warnf("Error closing TUN %s", tun.Name())
		}
	}()

	s.log.Infof("Allocated TUN %s", tun.Name())

	tunIP, tunGateway, allowTrafficToLocalNet, err := s.shakeHands(conn, cHello, tun.Name())
	if err != nil {
		s.log.WithError(err).Errorf("Error negotiating with client %s", conn.RemoteAddr())
		return
	}
	defer allowTrafficToLocalNet()

	if err := s.SetupTUN(tun.Name(), tunIP.String()+TUNNetmaskCIDR, tunGateway.String(), TUNMTU); err != nil {
		s.log.WithError(err).Errorf("Error setting up TUN %s", tun.Name())
		return
	}

	connToTunDoneCh := make(chan struct{})
	tunToConnCh := make(chan struct{})
	go func() {
		defer close(connToTunDoneCh)

		if _, err := io.Copy(tun, conn); err != nil {
			// when the vpn-client is closed we get the error "EOF"
			if err.Error() != io.EOF.Error() {
				s.log.WithError(err).Errorf("Error resending traffic from VPN client to TUN %s", tun.Name())
			}
		}
	}()
	go func() {
		defer close(tunToConnCh)

		if _, err := io.Copy(conn, tun); err != nil {
			// when the vpn-client is closed we get the error "read tun: file already closed"
			if err.Error() != "read tun: file already closed" {
				s.log.WithError(err).Errorf("Error resending traffic from TUN %s to VPN client", tun.Name())
			}
		}
	}()

	// only one side may fail here, so we wait till at least one fails
	select {
	case <-connToTunDoneCh:
	case <-tunToConnCh:
	}
}

// clientHelloTimeout bounds the wait for the first message of a client.
const clientHelloTimeout = 30 * time.Second

// shakeHands answers cHello for the session on the interface tunName.
func (s *Server) shakeHands(conn net.Conn, cHello ClientHello, tunName string) (tunIP, tunGateway netip.Addr, unsecureVPN func(), err error) {
	// default value
	unsecureVPN = func() {}

	s.log.Debugf("Got client hello: %v", cHello)

	for _, ip := range cHello.UnavailablePrivateIPs {
		if err := s.ipGen.Reserve(ip); err != nil {
			// this happens only on malformed IP
			s.sendServerErrHello(conn, HandshakeStatusBadRequest)
			return netip.Addr{}, netip.Addr{}, nil, fmt.Errorf("error reserving IP %s: %w", ip.String(), err)
		}
	}

	subnet, err := s.ipGen.Next()
	if err != nil {
		s.sendServerErrHello(conn, HandshakeNoFreeIPs)
		return netip.Addr{}, netip.Addr{}, nil, fmt.Errorf("error getting free subnet IP: %w", err)
	}

	subnetOctets, err := fetchIPv4Octets(subnet)
	if err != nil {
		s.sendServerErrHello(conn, HandshakeStatusInternalError)
		return netip.Addr{}, netip.Addr{}, nil, fmt.Errorf("error breaking IP into octets: %w", err)
	}

	// basically IP address comprised of `subnetOctets` items is the IP address of the subnet,
	// we're going to work with. In this subnet we're giving 4 IP addresses: IP and gateway for
	// the server-side TUN and IP and gateway for the client-side TUN. We do this as follows:
	// - Server-side TUN gateway = subnet IP + 1
	// - Server-side TUN IP = subnet IP + 2
	// - Client-side TUN gateway = subnet IP + 3
	// - Client-site TUN IP = subnet IP + 4

	sTUNIP := netip.AddrFrom4([4]byte{subnetOctets[0], subnetOctets[1], subnetOctets[2], subnetOctets[3] + 2})
	sTUNGateway := netip.AddrFrom4([4]byte{subnetOctets[0], subnetOctets[1], subnetOctets[2], subnetOctets[3] + 1})

	cTUNIP := netip.AddrFrom4([4]byte{subnetOctets[0], subnetOctets[1], subnetOctets[2], subnetOctets[3] + 4})
	cTUNGateway := netip.AddrFrom4([4]byte{subnetOctets[0], subnetOctets[1], subnetOctets[2], subnetOctets[3] + 3})

	if s.cfg.Secure {
		if err := BlockTUNToLocalNetwork(tunName); err != nil {
			s.sendServerErrHello(conn, HandshakeStatusInternalError)
			return netip.Addr{}, netip.Addr{}, nil,
				fmt.Errorf("error securing local network for %s: %w", tunName, err)
		}

		unsecureVPN = func() {
			if err := AllowTUNToLocalNetwork(tunName); err != nil {
				s.log.WithError(err).Error("Error allowing traffic to local network")
			}
		}
	}

	sHello := ServerHello{
		Status:     HandshakeStatusOK,
		TUNIP:      cTUNIP,
		TUNGateway: cTUNGateway,
	}

	if err := WriteJSON(conn, &sHello); err != nil {
		unsecureVPN()
		return netip.Addr{}, netip.Addr{}, nil, fmt.Errorf("error finishing handshake: error sending server hello: %w", err)
	}

	return sTUNIP, sTUNGateway, unsecureVPN, nil
}

func (s *Server) setAppStatus(status appserver.AppDetailedStatus) {
	if err := s.appCl.SetDetailedStatus(string(status)); err != nil {
		s.log.WithError(err).Warnf("Failed to set status %v", status)
	}
}

func (s *Server) setAppError(appErr error) {
	if err := s.appCl.SetError(appErr.Error()); err != nil {
		s.log.WithError(err).Warnf("Failed to set error %v", appErr)
	}
}

func (s *Server) sendServerErrHello(conn net.Conn, status HandshakeStatus) {
	sHello := ServerHello{
		Status: status,
	}

	if err := WriteJSON(conn, &sHello); err != nil {
		s.log.WithError(err).Warn("Error sending server hello")
	}
}

// getRemotePK extracts the remote public key from the connection
func (s *Server) getRemotePK(conn net.Conn) (cipher.PubKey, error) {
	// Try direct type assertion first (app framework connections already use appnet.Addr)
	if rAddr, ok := conn.RemoteAddr().(appnet.Addr); ok {
		return rAddr.PubKey, nil
	}

	// Fall back to ConvertAddr for other connection types (dmsg, routing)
	addr, err := appnet.ConvertAddr(conn.RemoteAddr())
	if err != nil {
		return cipher.PubKey{}, fmt.Errorf("failed to get remote address: %w", err)
	}

	return addr.PubKey, nil
}
