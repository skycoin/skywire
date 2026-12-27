// Package skysocks pkg/skysocks/localresolver.go c4-app-proxy
//
// Mesh names answered by the visor's resolving proxies over this app's data plane, with no
// exit and one listener (see pkg/app/appnet/local_service.go).
package skysocks

import (
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/routing"
)

// LocalResolvers is the set of this visor's resolving proxies and the dial to reach them.
// A nil one answers for nothing.
type LocalResolvers struct {
	svcs []appnet.LocalService
	dial func(port routing.Port) (net.Conn, error)
}

// NewLocalResolvers keeps services with a hostname suffix. dial must reach the port on this
// visor's own PK, and a nil dial answers for nothing.
func NewLocalResolvers(svcs []appnet.LocalService, dial func(port routing.Port) (net.Conn, error)) *LocalResolvers {
	if dial == nil {
		return nil
	}
	keep := make([]appnet.LocalService, 0, len(svcs))
	for _, svc := range svcs {
		if len(svc.Suffixes) > 0 {
			keep = append(keep, svc)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	return &LocalResolvers{svcs: keep, dial: dial}
}

// Suffixes lists every hostname suffix this set answers for, for a log line.
func (r *LocalResolvers) Suffixes() []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, svc := range r.svcs {
		out = append(out, svc.Suffixes...)
	}
	return out
}

// PortFor returns the resolver for host, matching suffixes on a label boundary.
func (r *LocalResolvers) PortFor(host string) (routing.Port, bool) {
	if r == nil || host == "" {
		return 0, false
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, svc := range r.svcs {
		for _, suffix := range svc.Suffixes {
			s := strings.ToLower(suffix)
			if !strings.HasPrefix(s, ".") {
				s = "." + s
			}
			// A name that is only the suffix ("skynet") is not a mesh name: there
			// is no destination label in front of it.
			if len(h) > len(s) && strings.HasSuffix(h, s) {
				return svc.Port, true
			}
		}
	}
	return 0, false
}

// Dial opens a connection to the resolver on port.
func (r *LocalResolvers) Dial(port routing.Port) (net.Conn, error) {
	if r == nil || r.dial == nil {
		return nil, fmt.Errorf("no local resolver dial for port %d", port)
	}
	return r.dial(port)
}

// openWindow bounds the handshake with the resolver. It is in-process, so this
// is only a guard against a wedged handler pinning the browser's goroutine.
const openWindow = 10 * time.Second

// Open dials the resolver and replays greeting and CONNECT. It is sequential because
// net.Pipe has no buffer and pipelining would deadlock.
func (r *LocalResolvers) Open(port routing.Port, greeting, req []byte) (net.Conn, error) {
	conn, err := r.Dial(port)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(openWindow)) //nolint:errcheck

	if _, err := conn.Write(greeting); err != nil {
		closeConn(conn)
		return nil, fmt.Errorf("local resolver: write greeting: %w", err)
	}

	method := make([]byte, 2)
	if _, err := io.ReadFull(conn, method); err != nil {
		closeConn(conn)
		return nil, fmt.Errorf("local resolver: read method reply: %w", err)
	}
	if method[0] != 0x05 || method[1] != 0x00 {
		closeConn(conn)
		return nil, fmt.Errorf("local resolver selected non-no-auth method %v", method)
	}

	if _, err := conn.Write(req); err != nil {
		closeConn(conn)
		return nil, fmt.Errorf("local resolver: write request: %w", err)
	}

	// The splice that follows is deadline-free, like the exit's.
	_ = conn.SetDeadline(time.Time{}) //nolint:errcheck
	return conn, nil
}

func closeConn(conn net.Conn) {
	_ = conn.Close() //nolint:errcheck
}

// Splice copies both ways with half-close until both end, so a finished client still gets
// the reply. It is not on Client, as the disconnected listener has none.
func Splice(browser, resolver net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(resolver, browser) //nolint:errcheck
		halfCloseWrite(resolver)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(browser, resolver) //nolint:errcheck
		halfCloseWrite(browser)
		done <- struct{}{}
	}()
	<-done
	<-done
}

// localResolverRefreshInterval is how often a client holding NO resolvers
// re-asks the visor for them.
const localResolverRefreshInterval = time.Minute

// resolverRefresher boxes the lookup for atomic swap, since it is installed after the
// keepalive goroutine starts.
type resolverRefresher struct{ fn func() *LocalResolvers }

// SetLocalResolverRefresh installs the lookup consulted on each keepalive tick, since
// resolvers may publish after this app connects.
func (c *Client) SetLocalResolverRefresh(refresh func() *LocalResolvers) {
	if refresh == nil {
		c.resolverRefresh.Store(nil)
		return
	}
	c.resolverRefresh.Store(&resolverRefresher{fn: refresh})
}

// pullLocalResolvers re-reads resolvers once per localResolverRefreshInterval, keeping the
// set if empty. Only the keepalive goroutine may call it.
func (c *Client) pullLocalResolvers(now time.Time) {
	refresh := c.resolverRefresh.Load()
	if refresh == nil || refresh.fn == nil {
		return
	}
	if !c.resolverRefreshedAt.IsZero() && now.Sub(c.resolverRefreshedAt) < localResolverRefreshInterval {
		return
	}
	c.resolverRefreshedAt = now
	if r := refresh.fn(); r != nil {
		c.SetLocalResolvers(r)
	}
}
