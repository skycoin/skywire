// Package network pkg/transport/network/client_resolved.go c2-net-transport
//
// Carriers that need the address resolver: stcpr, sudph and quic.
package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// makeResolvedClient builds an STCPR, SUDPH or QUIC carrier. A nil AR makes dials fail at
// resolve time, which dmsg-only deployments never reach.
func (f *ClientFactory) makeResolvedClient(netType types.Type, generic *genericClient, port int) (Client, error) {
	ar, _ := f.ARClient.(addrresolver.APIClient)
	resolved := &resolvedClient{genericClient: generic, ar: ar}
	// A type rides the unified port only when its per-type port is 0.
	switch netType {
	case types.STCPR:
		c := newStcpr(resolved, port)
		if lis := f.stcprSharedListenerFor(port); lis != nil {
			c.(*stcprClient).sharedListener = lis.lease()
		}
		return c, nil
	case types.SUDPH:
		c, err := makeSudphClient(resolved, port)
		if err != nil {
			return nil, err
		}
		if sc := f.sharedUDPConnFor(protoSUDPH, port); sc != nil {
			c.(*sudphClient).sharedConn = sc
		}
		return c, nil
	case types.QUIC:
		c, err := makeQuicClient(resolved, port)
		if err != nil {
			return nil, err
		}
		c.(*quicClient).table = f.QUICTable // static PK→addr pins (AR-free dial)
		if sc := f.sharedUDPConnFor(protoQUIC, port); sc != nil {
			c.(*quicClient).sharedConn = sc
			// Ride the shared QUIC multiplexer (coexist with WT by ALPN) when the
			// unified UDP socket is active and quic_port is ephemeral.
			if m, ok := f.sharedQUIC.(*sharedQUICMux); ok {
				c.(*quicClient).mux = m
			}
		}
		return c, nil
	}
	return nil, fmt.Errorf("cannot initiate client, type %s not supported", netType)
}

// resolvedClient wraps genericClient for transport types that use AR to find remote
// addresses.
type resolvedClient struct {
	*genericClient
	ar addrresolver.APIClient
}

type dialFunc func(ctx context.Context, addr string) (net.Conn, error)

// dialVisor gets the target's address from AR and dials it with the type-specific dial.
func (c *resolvedClient) dialVisor(ctx context.Context, rPK cipher.PubKey, dial dialFunc) (net.Conn, error) {
	visorData, err := c.ar.Resolve(ctx, string(c.netType), rPK)
	if err != nil {
		return nil, fmt.Errorf("resolve PK: %w", err)
	}
	c.log.Debugf("Resolved PK %v to visor data %v", rPK, visorData)

	// For self-connections (rPK == local PK), always try local addresses first
	// to avoid NAT hairpinning issues when connecting via public IP
	selfConnection := rPK == c.lPK

	// Check if the remote visor shares our public IP (same NAT)
	// In this case, we should try LAN addresses first to avoid NAT hairpinning issues
	samePublicIP := false
	localPublicIP := c.ar.LocalPublicIP()
	if localPublicIP != "" && visorData.RemoteAddr != "" {
		remoteIP := visorData.RemoteAddr
		// Extract just the IP if RemoteAddr includes a port
		if host, _, err := net.SplitHostPort(remoteIP); err == nil {
			remoteIP = host
		}
		samePublicIP = localPublicIP == remoteIP
		if samePublicIP {
			c.log.Debugf("Remote visor shares same public IP (%s), trying LAN addresses first", localPublicIP)
		}
	}

	var lanErr error
	hosts := visorData.Addresses
	lanFirst := visorData.Local || selfConnection || samePublicIP
	if !lanFirst && onSameLAN(ctx) {
		hosts = netutil.OnNetworks(visorData.Addresses, localNetworks())
		lanFirst = len(hosts) > 0
	}
	if lanFirst {
		if selfConnection {
			c.log.Debug("Detected self-connection, trying local addresses to avoid NAT issues")
		}
		// Get the public IP to filter it out from LAN addresses
		remotePublicIP := visorData.RemoteAddr
		if host, _, err := net.SplitHostPort(remotePublicIP); err == nil {
			remotePublicIP = host
		}
		for _, host := range hosts {
			// Skip loopback addresses unless it's a self-connection
			if !selfConnection && (host == "127.0.0.1" || host == "::1") {
				continue
			}
			// Skip the public IP - we'll fall back to it anyway
			if host == remotePublicIP {
				continue
			}
			addr := net.JoinHostPort(host, visorData.Port)
			c.log.Debugf("Trying LAN address: %s", addr)
			lanCtx, cancel := c.withAttemptTimeout(ctx, lanAttemptTimeout)
			conn, err := dial(lanCtx, addr)
			cancel()
			if err == nil {
				c.log.Debugf("Successfully connected via LAN address: %s", addr)
				return conn, nil
			}
			lanErr = err
			c.log.WithError(err).Debugf("Failed to dial %s, trying next address", addr)
		}
	}

	conn, err := c.dialPublic(ctx, visorData, dial)
	if err != nil && lanErr != nil {
		return nil, fmt.Errorf("%w (its local network addresses failed too: %s)", err, dialErrorReason(lanErr))
	}
	return conn, err
}

// dialErrorReason is err without the address, as the error may reach other visors.
func dialErrorReason(err error) string {
	var opErr *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.As(err, &opErr) && opErr.Err != nil:
		return opErr.Err.Error()
	}
	return "no connection"
}

// dialPublic dials the public addresses of a visor.
func (c *resolvedClient) dialPublic(ctx context.Context, visorData addrresolver.VisorData, dial dialFunc) (net.Conn, error) {
	// Try v6 first within v6HeadStart, then v4, sequentially to avoid a double noise handshake.
	// Single-stack peers are dialed directly (#1525).
	addrV4 := canonicalAddr(visorData.RemoteAddr, visorData.Port)
	addrV6 := canonicalAddr(visorData.RemoteAddrV6, visorData.Port)
	if addrV4 != "" && !ipv6Routed() {
		addrV6 = ""
	}
	switch {
	case addrV6 != "" && addrV4 != "":
		c.log.Debugf("Happy Eyeballs: dual-stack %s (v6) / %s (v4)", addrV6, addrV4)
		window := v6HeadStart
		if c.netType == types.SUDPH {
			window = v6HeadStartSettled
		}
		return happyEyeballsDial(ctx, addrV6, addrV4, window, dial, c.log)
	case addrV6 != "":
		c.log.Debugf("Dialing v6-only public address: %s", addrV6)
		return dial(ctx, addrV6)
	case addrV4 != "":
		c.log.Debugf("Dialing v4-only public address: %s", addrV4)
		return dial(ctx, addrV4)
	default:
		return nil, fmt.Errorf("visor data has neither RemoteAddr nor RemoteAddrV6")
	}
}

// ipv6Routed reports whether this host has an IPv6 route, a variable for tests.
var ipv6Routed = func() bool {
	_, v6 := netutil.RouteSourceIPs()
	return v6 != ""
}

// v6HeadStart bounds the v6 attempt, RFC 8305's 250ms widened to 1s for slow v6 routes.
const v6HeadStart = time.Second

// For sudph an attempt includes the hole punch and the handshake, so it gets
// more time. A LAN address answers at once or is not the peer's.
const (
	v6HeadStartSettled = 5 * time.Second
	lanAttemptTimeout  = 3 * time.Second
)

// withAttemptTimeout bounds one of several attempts of a sudph dial.
func (c *resolvedClient) withAttemptTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if c.netType != types.SUDPH {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

// happyEyeballsDial tries v6 within window, then v4, one socket at a time. ctx still bounds
// the whole dial.
func happyEyeballsDial(ctx context.Context, addrV6, addrV4 string, window time.Duration, dial dialFunc, log *logging.Logger) (net.Conn, error) {
	v6Ctx, cancel := context.WithTimeout(ctx, window)
	conn, v6Err := dial(v6Ctx, addrV6)
	cancel()
	if v6Err == nil {
		log.Debugf("Happy Eyeballs: v6 connected: %s", addrV6)
		return conn, nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("happy eyeballs: ctx done during v6 attempt: %w", ctx.Err())
	}
	log.WithError(v6Err).Debugf("Happy Eyeballs: v6 %s failed, falling back to v4 %s", addrV6, addrV4)
	conn, v4Err := dial(ctx, addrV4)
	if v4Err != nil {
		return nil, fmt.Errorf("happy eyeballs: v6 (%s) failed: %v; v4 (%s) failed: %w", addrV6, v6Err, addrV4, v4Err)
	}
	log.Debugf("Happy Eyeballs: v4 fallback connected: %s", addrV4)
	return conn, nil
}
