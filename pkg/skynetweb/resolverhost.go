// Package skynetweb pkg/skynetweb/resolverhost.go c3-app-skynet
//
// Shared parser for resolver hostnames used by BOTH the skynet resolving
// proxy (.skynet) and the dmsg resolving proxy (.dmsg). It generalizes the
// existing "<vhost>.<pk>.<suffix>" form to carry an optional routing chain:
//
//	[<vhost>.]<r1>.<r2>…<rN>.<destPK>.<suffix>[:port]
//
// The destination PK is the label immediately before the suffix (unchanged
// from the existing convention, so single-PK hostnames parse identically).
// Labels to its LEFT that are PK-shaped or TpID-shaped form the routing chain,
// returned in SOURCE order (route[0] nearest the source, route[len-1] nearest
// the destination). Everything to the left of the first label that is neither a
// PK nor a TpID is the vhost, returned for Host-header rewriting.
//
// The suffix decides what the routing labels MEAN — the parser only extracts
// and classifies them:
//   - ".dmsg":   a single rendezvous dmsg SERVER (a PK) to dial the dest through.
//   - ".skynet": the route to the destination, where each hop is either a visor
//     PK (any/auto transport) or a specific transport ID (uuid).
//
// Classification is purely by shape — a PK label is 53-char base32 or 66-char
// hex; a TpID label is a 32-char hex or 36-char dashed uuid. An ordinary vhost
// label ("magnetosphere", "net") matches none of these. The one ambiguity left
// out of scope: a vhost label that is itself exactly PK- or TpID-shaped.
package skynetweb

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// RouteLabel is one parsed routing-chain element: either a visor public key
// (auto/any transport) or a specific transport ID.
type RouteLabel struct {
	ByTpID bool
	PK     cipher.PubKey // valid when !ByTpID
	TpID   uuid.UUID     // valid when ByTpID
}

// classifyRouteLabel reports whether label is a routing element (PK or TpID)
// and, if so, which. A non-routing label (the vhost boundary) returns ok=false.
// PK and TpID shapes don't overlap (66/53 vs 32/36 chars), so order is safe.
func classifyRouteLabel(label string) (RouteLabel, bool) {
	if pk, err := parsePKLabel(label); err == nil {
		return RouteLabel{PK: pk}, true
	}
	if id, err := uuid.Parse(label); err == nil {
		return RouteLabel{ByTpID: true, TpID: id}, true
	}
	return RouteLabel{}, false
}

// ParseResolverHost parses host into its vhost, routing chain, destination PK
// and port. suffix must start with "." (e.g. ".dmsg", ".skynet"). It errors
// when the host doesn't end in suffix or the destination label isn't a valid PK.
//
// aliases maps a human-friendly destination label (e.g. "skywire") to a PK, so
// "skywire.dmsg" resolves exactly like "<pk>.dmsg". Nil/empty disables aliasing.
func ParseResolverHost(host, suffix string, aliases map[string]cipher.PubKey) (vhost string, route []RouteLabel, dest cipher.PubKey, port uint16, err error) {
	h, err := ResolverNames{Aliases: aliases}.Parse(host, suffix)
	return h.Vhost, h.Route, h.Dest, h.Port, err
}

// NameLookup finds the visor a destination label names besides a key or an
// alias, such as a contact, with the ports of its named services.
type NameLookup func(label string) (pk cipher.PubKey, services map[string]uint16, ok bool)

// ResolverNames are the names a destination label may be. A key always wins,
// then Aliases, then Lookup.
type ResolverNames struct {
	Aliases map[string]cipher.PubKey
	Lookup  NameLookup
}

// ResolverHost is a parsed resolver host.
type ResolverHost struct {
	Vhost string
	Route []RouteLabel
	Dest  cipher.PubKey
	// Port is the port in the host, 80 when it names none.
	Port uint16
	// ServicePort is the port of the named service the vhost picked, as in
	// jellyfin.myhomeserver.dmsg, or 0.
	ServicePort uint16
}

// WebPort is the port to dial for a request to the web port p: the named
// service's port when p is 80, since a URL without a port cannot be told from
// one with :80 once it reaches a proxy. Callers pass the port after any TLS
// termination, so https to a service reaches it too.
func (h ResolverHost) WebPort(p uint16) uint16 {
	if h.ServicePort != 0 && p == 80 {
		return h.ServicePort
	}
	return p
}

// Parse parses host as ParseResolverHost does, and resolves a destination label
// that is not a key through n.
func (n ResolverNames) Parse(host, suffix string) (ResolverHost, error) {
	var h ResolverHost
	hostPart, portStr, withPort := splitHostPort(host)
	h.Port = 80
	if withPort {
		p, perr := parseUint16(portStr)
		if perr != nil {
			return ResolverHost{}, fmt.Errorf("invalid port %q: %w", portStr, perr)
		}
		h.Port = p
	}

	if len(hostPart) <= len(suffix) || hostPart[len(hostPart)-len(suffix):] != suffix {
		return ResolverHost{}, fmt.Errorf("host %q has no suffix %q", hostPart, suffix)
	}
	stripped := hostPart[:len(hostPart)-len(suffix)]
	if stripped == "" {
		return ResolverHost{}, fmt.Errorf("host %q has no labels before %q", host, suffix)
	}

	labels := strings.Split(stripped, ".")
	last := len(labels) - 1

	// Destination = the label adjacent to the suffix (must be a PK — a route
	// always ends at a visor, never a transport).
	var services map[string]uint16
	dest, err := parsePKLabel(labels[last])
	if err != nil {
		aliasPK, ok := n.Aliases[labels[last]]
		if !ok && n.Lookup != nil {
			aliasPK, services, ok = n.Lookup(strings.ToLower(labels[last]))
		}
		if !ok {
			return ResolverHost{}, fmt.Errorf("invalid destination PK %q: %w", labels[last], err)
		}
		dest = aliasPK
	}
	h.Dest = dest

	// Walk left while labels classify as routing elements (PK or TpID),
	// collecting nearest-the-dest first. The first non-routing label is the
	// vhost boundary.
	i := last - 1
	var nearestDestFirst []RouteLabel
	for ; i >= 0; i-- {
		rl, ok := classifyRouteLabel(labels[i])
		if !ok {
			break
		}
		nearestDestFirst = append(nearestDestFirst, rl)
	}

	// Reverse to source order (route[0] = nearest the source).
	h.Route = make([]RouteLabel, 0, len(nearestDestFirst))
	for _, rl := range slices.Backward(nearestDestFirst) {
		h.Route = append(h.Route, rl)
	}

	if i >= 0 {
		h.Vhost = strings.Join(labels[:i+1], ".")
	}
	// A vhost that names one of the visor's services picks its port and is not
	// sent on as a vhost.
	if p, ok := services[strings.ToLower(h.Vhost)]; ok {
		h.ServicePort, h.Vhost = p, ""
	}
	return h, nil
}
