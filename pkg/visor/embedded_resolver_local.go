// Package visor pkg/visor/embedded_resolver_local.go c3-vis-core
// Resolving proxies as local services. Only this visor's own apps may reach them, since a
// resolver holds its aliases, MITM CA and exit. See pkg/app/appnet/local_service.go.
package visor

import (
	"math"
	"net"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
)

// localResolverPublisher is implemented by both embedded resolving proxies, so
// one call wires either kind.
type localResolverPublisher interface {
	setLocalPublish(publish func(svc appnet.LocalService, serve func(net.Conn)), unpublish func(port routing.Port))
}

// wireLocalResolverPublish lets rt publish itself under this visor's own PK, which is the
// only PK an app knows, even when a dmsg resolver runs under a separate identity.
func (v *Visor) wireLocalResolverPublish(rt localResolverPublisher) {
	if rt == nil {
		return
	}
	rt.setLocalPublish(v.publishLocalResolver, v.unpublishLocalResolver)
}

// statusRequestsKept is how many recent resolver requests the status pages
// can show.
const statusRequestsKept = 200

// requestRecorder is a resolver runtime that records its requests.
type requestRecorder interface {
	setRequestLog(*proxystatus.RequestLog)
}

// wireResolverRequests has rt record its requests in the visor's shared log.
func (v *Visor) wireResolverRequests(rt requestRecorder) {
	if rt != nil {
		rt.setRequestLog(v.requestLog)
	}
}

func (v *Visor) publishLocalResolver(svc appnet.LocalService, serve func(net.Conn)) {
	if v.conf == nil || serve == nil {
		return
	}
	appnet.RegisterLocalService(v.conf.PK, svc, serve)
	// A visor assembled without a logger reaches this from a test that drives a
	// real resolver runtime, so the log line cannot assume one.
	if v.log != nil {
		v.log.WithField("port", svc.Port).WithField("service", svc.Label).WithField("suffixes", svc.Suffixes).
			Debug("Published resolving proxy as a local service for this visor's apps")
	}
}

func (v *Visor) unpublishLocalResolver(port routing.Port) {
	if v.conf == nil {
		return
	}
	appnet.UnregisterLocalService(v.conf.PK, port)
}

// setLocalPublish implements localResolverPublisher.
func (e *EmbeddedSkynetWeb) setLocalPublish(publish func(appnet.LocalService, func(net.Conn)), unpublish func(routing.Port)) {
	e.mu.Lock()
	e.publishLocal, e.unpublishLocal = publish, unpublish
	e.mu.Unlock()
}

// setLocalPublish implements localResolverPublisher.
func (e *EmbeddedDmsgWeb) setLocalPublish(publish func(appnet.LocalService, func(net.Conn)), unpublish func(routing.Port)) {
	e.mu.Lock()
	e.publishLocal, e.unpublishLocal = publish, unpublish
	e.mu.Unlock()
}

// localPublishHooks returns the publish and unpublish hooks for a resolver. Both are
// nil-safe, so an unwired resolver or an invalid port gets no local service.
func localPublishHooks(publish func(appnet.LocalService, func(net.Conn)), unpublish func(routing.Port), port uint, label, suffix string) (onPublish func(func(net.Conn)), cleanup func()) {
	if publish == nil || port == 0 || port > math.MaxUint16 {
		return nil, func() {}
	}
	svc := appnet.LocalService{Port: routing.Port(port), Label: label} //nolint:gosec // bounded above
	if suffix != "" {
		svc.Suffixes = []string{suffix}
	}
	return func(serve func(net.Conn)) {
			publish(svc, serve)
		}, func() {
			if unpublish != nil {
				unpublish(svc.Port)
			}
		}
}
