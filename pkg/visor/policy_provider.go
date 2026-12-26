// Package visor pkg/visor/policy_provider.go c3-vis-core
// Implements policy.Provider for routing scripts. Geo tries the SD snapshot, then the direct
// transport IP, then an async AR resolve, then "??".
package visor

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/geoip"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// parsePK parses a hex PK string.
func parsePK(s string) (cipher.PubKey, bool) {
	var pk cipher.PubKey
	if err := pk.Set(s); err != nil {
		return cipher.PubKey{}, false
	}
	return pk, true
}

// sdGeoRefreshTTL bounds how often the SD geo snapshot is rebuilt, to spare each dial.
const sdGeoRefreshTTL = 5 * time.Minute

// arGeoTTL caches an AR country or miss per PK, and arResolveTimeout bounds each background
// resolve so goroutines do not leak.
const (
	arGeoTTL         = 30 * time.Minute
	arResolveTimeout = 4 * time.Second
)

// arGeoEntry is a cached AR country, "??" for a miss so it is not retried within the TTL.
type arGeoEntry struct {
	country string
	expires time.Time
}

// visorPolicyProvider implements policy.Provider on the running visor's state.
type visorPolicyProvider struct {
	tpM   *transport.Manager
	visor *Visor // for CXOSubMgr access + servicesFromCXO/HTTP fallback

	geoMu sync.Mutex

	// PK to country from SD, refreshed inline on TTL with no goroutine.
	sdMu      sync.RWMutex
	sdGeo     map[string]string // hex PK → ISO country code
	sdExpires time.Time

	hypervisors map[string]struct{} // hex PK → present
	trusted     map[string]struct{} // hex PK → present (dmsgpty whitelist + hypervisors)

	// AR geo cache for hops neither in SD nor direct neighbors. Resolves run off the dial path,
	// and arInFlight dedups them.
	arMu       sync.Mutex
	arGeo      map[string]arGeoEntry
	arInFlight map[string]struct{}
}

func newVisorPolicyProvider(v *Visor) *visorPolicyProvider {
	p := &visorPolicyProvider{
		tpM:         v.tpM,
		visor:       v,
		hypervisors: make(map[string]struct{}),
		trusted:     make(map[string]struct{}),
		arGeo:       make(map[string]arGeoEntry),
		arInFlight:  make(map[string]struct{}),
	}

	// The geoip DB opens on first use (geoip.Shared) since it costs about 60 MB of heap.
	// If it fails, Geo() returns "??".

	// Pre-build the hypervisor set from config. Hypervisors are
	// auto-trusted (they're the operator's control plane).
	for _, pk := range v.conf.Hypervisors {
		p.hypervisors[pk.Hex()] = struct{}{}
		p.trusted[pk.Hex()] = struct{}{}
	}

	// The trust set comes from the pty whitelist.
	if v.conf.Pty != nil {
		for _, pk := range v.conf.Pty.Whitelist {
			p.trusted[pk.Hex()] = struct{}{}
		}
	}

	return p
}

// Geo implements policy.Provider, trying SD, the direct transport IP, then AR. It returns
// "??" when none gives a country.
func (p *visorPolicyProvider) Geo(pk string) string {
	pkLower := strings.ToLower(pk)

	// 1. SD snapshot — the only path that works for multihop
	// intermediates the visor has no direct transport to.
	if c := p.sdGeoForPK(pkLower); c != "" {
		return c
	}

	// 2. Direct-transport IP + embedded geoip.
	if geoip.Embedded() && p.tpM != nil {
		if pubkey, ok := parsePK(pk); ok {
			ip := p.remoteIPForPeer(pubkey)
			if ip != "" {
				p.geoMu.Lock()
				res, err := p.geoLookup(ip)
				p.geoMu.Unlock()
				if err == nil && res != nil && res.CountryCode != "" {
					return res.CountryCode
				}
			}
			// 3. AR-resolve IP + embedded geoip (off hot path).
			if c := p.arGeoForPK(pubkey, pkLower); c != "" {
				return c
			}
		}
	}
	return "??"
}

// arGeoForPK returns the cached AR country or "". A miss starts one background resolve, so
// the dial path never blocks on AR.
func (p *visorPolicyProvider) arGeoForPK(pk cipher.PubKey, pkLower string) string {
	p.arMu.Lock()
	if e, ok := p.arGeo[pkLower]; ok && time.Now().Before(e.expires) {
		c := e.country
		p.arMu.Unlock()
		if c == "??" {
			return ""
		}
		return c
	}
	// Resolve only with an AR client and geoip, and none already running for this PK.
	if p.tpM == nil || !geoip.Embedded() {
		p.arMu.Unlock()
		return ""
	}
	if _, running := p.arInFlight[pkLower]; running {
		p.arMu.Unlock()
		return ""
	}
	p.arInFlight[pkLower] = struct{}{}
	p.arMu.Unlock()

	go p.resolveARGeo(pk, pkLower)
	return ""
}

// resolveARGeo resolves and caches pk's country. It always records something, so arInFlight
// clears and a miss waits for the TTL.
func (p *visorPolicyProvider) resolveARGeo(pk cipher.PubKey, pkLower string) {
	country := "??"
	defer func() {
		p.arMu.Lock()
		p.arGeo[pkLower] = arGeoEntry{country: country, expires: time.Now().Add(arGeoTTL)}
		delete(p.arInFlight, pkLower)
		p.arMu.Unlock()
	}()

	if p.tpM == nil {
		return
	}
	ar := p.tpM.ARClient()
	if ar == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), arResolveTimeout)
	defer cancel()

	// stcpr and sudph both carry a routable RemoteAddr; try the
	// preferred direct type first, then the UDP-hole-punched one.
	for _, netType := range []tptypes.Type{tptypes.STCPR, tptypes.SUDPH} {
		vd, err := ar.Resolve(ctx, string(netType), pk)
		if err != nil {
			continue
		}
		if c := p.countryFromVisorData(vd); c != "" {
			country = c
			return
		}
	}
}

// countryFromVisorData returns the country of an AR record's IP (v4 preferred), or "".
func (p *visorPolicyProvider) countryFromVisorData(vd addrresolver.VisorData) string {
	for _, addr := range []string{vd.RemoteAddr, vd.RemoteAddrV6} {
		ip := hostFromAddr(addr)
		if ip == "" {
			continue
		}
		p.geoMu.Lock()
		res, err := p.geoLookup(ip)
		p.geoMu.Unlock()
		if err == nil && res != nil && res.CountryCode != "" {
			return res.CountryCode
		}
	}
	return ""
}

// hostFromAddr returns the host portion of a "host:port" address, or
// the input unchanged when it carries no port. Empty in, empty out.
func hostFromAddr(addr string) string {
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

// sdGeoForPK returns pk's country from the SD snapshot, refreshing it when stale, or "".
// pkLower must be lowercase.
func (p *visorPolicyProvider) sdGeoForPK(pkLower string) string {
	p.sdMu.RLock()
	fresh := time.Now().Before(p.sdExpires) && p.sdGeo != nil
	if fresh {
		c := p.sdGeo[pkLower]
		p.sdMu.RUnlock()
		return c
	}
	p.sdMu.RUnlock()

	p.refreshSDGeo()

	p.sdMu.RLock()
	defer p.sdMu.RUnlock()
	if p.sdGeo == nil {
		return ""
	}
	return p.sdGeo[pkLower]
}

// refreshSDGeo rebuilds the SD geo map from CXO, else HTTP. On total failure the old map
// stays and sdExpires is bumped so dials do not retry.
func (p *visorPolicyProvider) refreshSDGeo() {
	p.sdMu.Lock()
	defer p.sdMu.Unlock()

	// Double-check after acquiring write lock — another goroutine
	// may have refreshed while we were waiting.
	if time.Now().Before(p.sdExpires) && p.sdGeo != nil {
		return
	}

	if p.visor == nil {
		p.sdGeo = map[string]string{}
		p.sdExpires = time.Now().Add(sdGeoRefreshTTL)
		return
	}

	// Hold the CXO subscription open across the three walks so
	// the manager doesn't tear down the feed between types.
	if mgr := p.visor.CXOSubMgr(); mgr != nil {
		mgr.AcquireFor(TabRoutingPolicy)
		defer mgr.ReleaseFor(TabRoutingPolicy)
	}

	next := make(map[string]string)
	for _, t := range []string{
		servicedisc.ServiceTypeProxy,
		servicedisc.ServiceTypeVPN,
		servicedisc.ServiceTypeVisor,
	} {
		var entries []servicedisc.Service
		if services, ok := p.visor.servicesFromCXO(t, "", ""); ok {
			entries = services
		} else if services, err := p.visor.servicesFromDmsg(t, "", ""); err == nil {
			entries = services
		} else if p.visor.log != nil {
			p.visor.log.WithError(err).WithField("service_type", t).
				Debug("routing-policy provider: SD refresh failed for type; multihop geo coverage degraded.")
		}
		for i := range entries {
			s := &entries[i]
			if s.Geo == nil || s.Geo.Country == "" {
				continue
			}
			pkHex := strings.ToLower(s.Addr.PubKey().Hex())
			// Last write wins when a visor appears under several service types.
			next[pkHex] = s.Geo.Country
		}
	}
	p.sdGeo = next
	p.sdExpires = time.Now().Add(sdGeoRefreshTTL)
}

// Latency implements policy.Provider in ms from the transport tracker. Zero means unknown.
func (p *visorPolicyProvider) Latency(pk string) int {
	if p.tpM == nil {
		return 0
	}
	pubkey, ok := parsePK(pk)
	if !ok {
		return 0
	}
	if mt := p.preferredTransport(pubkey); mt != nil {
		return int(mt.GetLatency())
	}
	return 0
}

// Kind implements policy.Provider with the preferred transport's type, or "" with none.
func (p *visorPolicyProvider) Kind(pk string) string {
	if p.tpM == nil {
		return ""
	}
	pubkey, ok := parsePK(pk)
	if !ok {
		return ""
	}
	if mt := p.preferredTransport(pubkey); mt != nil {
		return string(mt.Entry.Type)
	}
	return ""
}

// Trusted implements policy.Provider. It is true for pty whitelist or hypervisor PKs.
func (p *visorPolicyProvider) Trusted(pk string) bool {
	_, ok := p.trusted[strings.ToLower(pk)]
	return ok
}

// Hypervisor implements policy.Provider. True when the PK is
// in conf.Hypervisors.
func (p *visorPolicyProvider) Hypervisor(pk string) bool {
	_, ok := p.hypervisors[strings.ToLower(pk)]
	return ok
}

// Connected implements policy.Provider. It is true with a live transport to the peer, and
// is a cheap map lookup, fit for the dial path.
func (p *visorPolicyProvider) Connected(pk string) bool {
	if p.tpM == nil {
		return false
	}
	pubkey, ok := parsePK(pk)
	if !ok {
		return false
	}
	return p.preferredTransport(pubkey) != nil
}

// preferredTransport returns the best existing transport to peer (stcpr, sudph, stcp, dmsg)
// or nil.
func (p *visorPolicyProvider) preferredTransport(peer cipher.PubKey) *transport.ManagedTransport {
	for _, t := range []tptypes.Type{tptypes.STCPR, tptypes.SUDPH, tptypes.STCP, tptypes.DMSG} {
		if mt, err := p.tpM.GetTransport(peer, t); err == nil && mt != nil {
			return mt
		}
	}
	return nil
}

// remoteIPForPeer returns the remote IP of the preferred transport, or "" with none or no
// routable IP, as on dmsg.
func (p *visorPolicyProvider) remoteIPForPeer(peer cipher.PubKey) string {
	mt := p.preferredTransport(peer)
	if mt == nil || mt.Entry.Type == tptypes.DMSG {
		return ""
	}
	return mt.RemoteIP()
}

// geoLookup resolves ip against the shared embedded database, opening it on
// first use.
func (p *visorPolicyProvider) geoLookup(ip string) (*geoip.Result, error) {
	db, err := geoip.Shared()
	if err != nil {
		return nil, err
	}
	return geoip.Lookup(db, ip)
}
