// Package appnet pkg/app/appnet/local_service.go c2-vis-appsvc
//
// Local services are in-process handlers that apps on this visor dial over net.Pipe.
// They are kept out of ServiceRegistry so that peers can never reach them.
package appnet

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// LocalHandler serves one connection and owns it for its lifetime: it reads
// requests, writes responses, and closes the conn when done.
type LocalHandler func(conn net.Conn)

// ErrNoLocalService is returned by DialLocalService for an address with no
// handler registered on it.
var ErrNoLocalService = errors.New("no local service registered on that address")

// LocalService describes an in-process service that apps on this visor may dial. Apps
// match on what it answers for instead of hard-coding a port.
type LocalService struct {
	// Port is the routing port an app dials on its own visor's PK. Resolving proxies use
	// their SOCKS5 port, which ValidateResolvers keeps unique.
	Port routing.Port
	// Label names the service in logs ("skynet_web", "dmsg_web").
	Label string
	// Suffixes are the hostname suffixes this service answers for, such as ".skynet" or
	// ".dmsg". Empty means the app must know the service by its label.
	Suffixes []string
}

// localKey identifies a local service. It leaves out the address family, because a local
// service is served before either skynet or dmsg is involved.
type localKey struct {
	pk   cipher.PubKey
	port routing.Port
}

type localService struct {
	svc     LocalService
	handler LocalHandler
}

// nolint: gochecknoglobals
var (
	localServices   = make(map[localKey]localService)
	localServicesMx sync.RWMutex
)

// RegisterLocalService makes handler reachable to local apps at this visor's pk:svc.Port.
// It overwrites any handler there, which a restarted resolver relies on.
func RegisterLocalService(pk cipher.PubKey, svc LocalService, handler LocalHandler) {
	localServicesMx.Lock()
	localServices[localKey{pk: pk, port: svc.Port}] = localService{svc: svc, handler: handler}
	localServicesMx.Unlock()
}

// UnregisterLocalService removes the handler on pk:port. No-op if none.
func UnregisterLocalService(pk cipher.PubKey, port routing.Port) {
	localServicesMx.Lock()
	delete(localServices, localKey{pk: pk, port: port})
	localServicesMx.Unlock()
}

// ClearLocalServices removes every registration. Mirrors ClearNetworkers, for
// tests.
func ClearLocalServices() {
	localServicesMx.Lock()
	localServices = make(map[localKey]localService)
	localServicesMx.Unlock()
}

// LocalServiceFor returns the service registered on addr, and whether addr
// names one at all.
func LocalServiceFor(addr Addr) (LocalService, bool) {
	localServicesMx.RLock()
	svc, ok := localServices[localKey{pk: addr.PubKey, port: addr.Port}]
	localServicesMx.RUnlock()
	return svc.svc, ok
}

// LocalServiceRegistered reports whether addr names a registered local service.
func LocalServiceRegistered(addr Addr) bool {
	_, ok := LocalServiceFor(addr)
	return ok
}

// LocalServices lists what an app on the visor owning pk can reach in-process,
// ordered by port so the answer is stable.
func LocalServices(pk cipher.PubKey) []LocalService {
	localServicesMx.RLock()
	out := make([]LocalService, 0, len(localServices))
	for key, svc := range localServices {
		if key.pk == pk {
			out = append(out, svc.svc)
		}
	}
	localServicesMx.RUnlock()
	slices.SortFunc(out, func(a, b LocalService) int {
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// DialLocalService runs the handler on its own goroutine over net.Pipe and returns the
// client end, with no transport, route or listener.
func DialLocalService(addr Addr) (net.Conn, error) {
	localServicesMx.RLock()
	svc, ok := localServices[localKey{pk: addr.PubKey, port: addr.Port}]
	localServicesMx.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoLocalService, addr)
	}

	clientEnd, serverEnd := net.Pipe()

	// RemoteAddr is this visor's own PK, so PK whitelists such as the dmsghttp landing page
	// treat a local app as authorized.
	go svc.handler(&localConn{Conn: serverEnd, local: addr, remote: addr})

	// The client end uses port 0 because there is no route group to name.
	return &localConn{
		Conn:   clientEnd,
		local:  Addr{Net: addr.Net, PubKey: addr.PubKey, Port: 0},
		remote: addr,
	}, nil
}

// localConn gives a net.Pipe conn the addresses the app plane expects: WrapConn
// converts both ends through ConvertAddr, which has no case for pipeAddr.
type localConn struct {
	net.Conn
	local  Addr
	remote Addr
}

// LocalAddr returns the app-side address of the pipe.
func (c *localConn) LocalAddr() net.Addr { return c.local }

// RemoteAddr returns the address of the local service being served.
func (c *localConn) RemoteAddr() net.Addr { return c.remote }
