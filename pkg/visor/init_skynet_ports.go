// Package visor pkg/visor/init_skynet_ports.go c3-vis-core
// Registers localhost service ports for skynet forwarding. Only registered ports are
// reachable, and dmsg-only ports are not included.
package visor

import (
	"context"
	"net"
	"strconv"

	"github.com/skycoin/skywire/pkg/logging"
)

// initSkynetForwardPorts registers localhost ports. It runs after services start so the
// ports are listening.
func initSkynetForwardPorts(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.conf == nil {
		return nil
	}

	// Never register cli_addr or http_addr, which would expose unauthed RPC. Skip ports
	// already served on dmsg, such as the log server.
	candidates := []struct {
		label string
		addr  string
	}{}
	// Apps register their own ports when they start. Only visor services are handled here.

	// Write the map directly, since RegisterTCPPort dials the port and some services may not
	// be up. Availability is rechecked at connect time.
	v.allowed.mu.Lock()
	registered := 0
	for _, c := range candidates {
		port := extractPort(c.addr)
		if port <= 0 {
			continue
		}
		if v.allowed.ports[port] {
			continue // already registered
		}
		v.allowed.ports[port] = true
		registered++
		log.WithField("port", port).WithField("service", c.label).
			Info("Registered port for skynet forwarding")
	}
	v.allowed.mu.Unlock()
	if registered > 0 {
		log.WithField("count", registered).
			Info("Skynet-forwardable ports registered; accessible via .skynet URLs")
	}

	// Recreate dmsg listeners for persisted forwarded ports.
	for _, fp := range v.forwardedPorts.List() {
		if fp.DMSG && fp.Port != 80 { // port 80 already has the log server listener
			v.startDmsgForwarder(fp.Port)
		}
	}

	// Restore persisted UDP ports and start the loop that bridges datagram routes to local
	// UDP services (#2607).
	v.registerUDPForwardPorts()
	go v.serveUDPForwards(log)

	return nil
}

// extractPort pulls the numeric port from an address string.
// Handles "host:port", ":port", and bare "port".
func extractPort(addr string) int {
	if addr == "" {
		return 0
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		// Maybe bare port number?
		portStr = addr
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return 0
	}
	return port
}
