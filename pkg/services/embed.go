// Package services pkg/services/embed.go c3-vis-appsvc
//
// An embedded service runs in a host such as the visor, mounted under a path prefix on its
// dmsg HTTP port, with its CXO work on the host's client and key.
package services

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	cxoregistry "github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// Host is what an embedding process provides to a service.
type Host struct {
	// DmsgClient is the host's dmsg client. If nil, only HTTP runs and no CXO publishers or
	// aggregators start.
	DmsgClient *dmsg.Client
	// PK and SK are the host's identity. Services that bind a CXO node
	// identity use SK; PK names the host on /health.
	PK cipher.PubKey
	SK cipher.SecKey
	// DmsgAddr is "<pk>:<port>", the dmsg address the service reports on
	// /health as its own.
	DmsgAddr string
	// Log is the host-supplied logger for the service.
	Log *logging.Logger
	// CXO lends the host's CXO nodes to the service's aggregators. Nil
	// when the host has none: the service then builds its own nodes.
	CXO CXOHost
}

// Embeddable is a Service that can run in a host. Embed starts it and returns the HTTP
// handler once it is up, and the service stops when ctx is canceled.
type Embeddable interface {
	Service
	Embed(ctx context.Context, host Host) (http.Handler, error)
}

// defaultPrefixes maps a service type to the path prefix it is mounted
// under when the block names none.
var defaultPrefixes = map[string]string{
	"transport-discovery": "/tpd",
	"address-resolver":    "/ar",
	"route-finder":        "/rf",
	"service-discovery":   "/sd",
	"dmsg-discovery":      "/dmsgd",
	"geoip":               "/geoip",
}

// Prefix returns the block's mount prefix from "prefix", the type default or "/<type>". It
// starts with "/" and never ends with one.
func (b *Block) Prefix() string {
	var probe struct {
		Prefix string `json:"prefix,omitempty"`
	}
	_ = json.Unmarshal(b.Raw, &probe) //nolint:errcheck // Raw already parsed once; a bad prefix falls through to the default
	p := probe.Prefix
	if p == "" {
		p = defaultPrefixes[b.Type]
	}
	if p == "" {
		p = "/" + b.Type
	}
	p = "/" + strings.Trim(p, "/")
	return p
}

// MarshalJSON writes the block back exactly as it was read, so a config
// that carries service blocks survives a load-and-save round trip.
func (b Block) MarshalJSON() ([]byte, error) {
	if len(b.Raw) == 0 {
		if b.Type == "" {
			return []byte("null"), nil
		}
		return json.Marshal(struct {
			Type string `json:"type"`
			Name string `json:"name,omitempty"`
		}{Type: b.Type, Name: b.Name})
	}
	return b.Raw, nil
}

// Mount attaches handler under prefix, stripping it from requests. The mux redirects the bare
// prefix to prefix/.
func Mount(mux *http.ServeMux, prefix string, handler http.Handler) {
	prefix = "/" + strings.Trim(prefix, "/")
	mux.Handle(prefix+"/", http.StripPrefix(prefix, handler))
}

// CXOHost lends the host's CXO nodes to an embedded service, since a port takes one listener.
// The host's own feed is handed over in-process, as no peer delivers it.
type CXOHost interface {
	// CXONode returns the host's node listening on port, or nil when the
	// host publishes nothing there.
	CXONode(port uint16) *node.Node
	// OnLocalRoot registers fn to receive every Root the host publishes
	// on port, starting with the current one.
	OnLocalRoot(port uint16, fn func(*cxoregistry.Root))
}
