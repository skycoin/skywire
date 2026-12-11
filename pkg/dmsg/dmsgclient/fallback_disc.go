// Package dmsgclient pkg/dmsg/dmsgclient/fallback_disc.go c1-net-dmsg
//
// The fallbackDiscClient is net/http-FREE (it only composes other
// disc.APIClient values), so it lives here untagged — usable from both the
// native (dmsghttp-backed) and TinyGo (dmsg-stream-backed) discovery-upgrade
// paths. The net/http-using bootstrap helpers (StartDmsgWith*,
// FallbackRoundTripper, cachingDiscClient) stay in cli_fallback.go behind
// //go:build !tinygo.
package dmsgclient

import (
	"context"
	"errors"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// fallbackDiscClient tries direct client first, falls back to HTTP discovery for unknown entries
type fallbackDiscClient struct {
	direct disc.APIClient
	http   disc.APIClient
	log    *logging.Logger
	// register routes the WRITE methods (Put/Post/DelEntry). When false
	// (the service variant), writes go to the direct client, which no-ops —
	// services run as direct clients and don't publish to dmsg-discovery.
	// When true (the visor variant), writes go to the HTTP client so the
	// caller's entry IS published to the real dmsg-discovery, while READS
	// still resolve direct-first. This lets one client both register itself
	// AND resolve seeded service/server PKs statically (no HTTP-over-dmsg
	// round-trip — the round-trip to the entry-less, root-of-trust dmsg-disc
	// is what hot-loops when the whole disc is dmsgfirst).
	register bool

	// published holds the keys this client has written an entry for. Their
	// reads go to the live discovery: the direct seed of a visor's own key is
	// a sequence-0 entry, and updating from it was refused as out of sequence.
	publishedMx sync.Mutex
	published   map[cipher.PubKey]struct{}
}

// NewFallbackDiscClient creates a discovery client that tries direct first, then HTTP.
// Used by callers that need to dial arbitrary client PKs registered in the real
// dmsg-discovery while keeping a pre-loaded direct.Client for the bootstrap server
// list (and any synthetic/seeded entries the caller wants to short-circuit).
// WRITES no-op (direct) — the non-registering "service" variant.
func NewFallbackDiscClient(direct, http disc.APIClient, log *logging.Logger) disc.APIClient {
	return &fallbackDiscClient{
		direct: direct,
		http:   http,
		log:    log,
	}
}

// NewRegisteringFallbackDiscClient is the visor variant: READS resolve
// direct-first (seeded service/server PKs short-circuit, no HTTP-over-dmsg
// round-trip), but WRITES (Put/Post/DelEntry) go to the HTTP client so the
// visor's own entry IS published to the real dmsg-discovery. This lets a
// SINGLE dmsg client both register itself and resolve bootstrap PKs
// statically — replacing the two-client (dmsgC discovery + dmsgDC direct)
// setup whose shared PK self-evicts on the dmsg servers.
func NewRegisteringFallbackDiscClient(direct, http disc.APIClient, log *logging.Logger) disc.APIClient {
	return &fallbackDiscClient{
		direct:   direct,
		http:     http,
		log:      log,
		register: true,
	}
}

// Entry tries direct client first, falls back to HTTP for unknown entries.
//
// A seeded SERVER-only hit is not the whole story any more: a dmsg server can
// be folded into a visor under one key (#4787), so the same PK is also a live
// CLIENT that peers and route setup dial. The seed only ever knew the server
// half, and answering with it made the caller conclude "entry is not of
// client" (dmsg error 102) without the live discovery ever being asked — every
// route through a folded visor failed at id reservation. For such a hit ask
// the live discovery and prefer its answer, which carries both halves; if the
// discovery cannot be reached the seed still serves the server bootstrap. A
// seed that already has a client half asks too, because getHTTPClient builds
// one for a service on the visor's own key and it has no version to publish.
// Synthetic seeds for service PKs are CLIENT-only entries, so they
// short-circuit as before and the discovery's own PK never recurses through here.
func (f *fallbackDiscClient) Entry(ctx context.Context, pk cipher.PubKey) (*disc.Entry, error) {
	if f.publishedOwn(pk) {
		return f.http.Entry(ctx, pk)
	}
	// Try direct client first
	entry, err := f.direct.Entry(ctx, pk)
	if err == nil && entry.Static == pk {
		if entry.Server != nil {
			if live, lerr := f.http.Entry(ctx, pk); lerr == nil && live != nil && live.Static == pk {
				return live, nil
			}
		}
		return entry, nil
	}

	// Fall back to HTTP discovery for unknown entries
	f.log.WithField("pk", pk.String()).Debug("Entry not in direct client, querying HTTP discovery")
	return f.http.Entry(ctx, pk)
}

// PostEntry ALWAYS no-ops via the direct client — even in the registering
// variant. The dmsg serve loop calls PostEntry PRE-session
// (initilizeClientEntry, "Initial post entry") BEFORE any session exists;
// routing that to HTTP-over-dmsg would dial dmsg-disc over the client's own
// not-yet-established sessions, blocking the serve loop on a chicken-egg and
// starving the rest of the server-dialing loop — the visor gets stuck on a
// single server / wedges. Durable registration is done by the POST-session
// updateClientEntry loop via PutEntry (runs only after sessions exist); the
// dmsg-disc setEntry handler upserts, so PutEntry creates the entry. Mirrors
// StartDmsgSelfHostedDisc, whose single client works precisely because its
// PostEntry no-ops and returns instantly so sessions can establish.
func (f *fallbackDiscClient) PostEntry(ctx context.Context, entry *disc.Entry) error {
	// EXCEPTION (registering variant): a never-before-registered client publishes its
	// FRESH entry via PostEntry, not PutEntry — updateClientEntryOnEndpoint does a
	// read-modify-write and, on "entry not found", registers a sequence-0 entry with
	// PostEntry; the PutEntry UPDATE path is only reached once an entry already
	// exists. So if the registering variant no-ops ALL PostEntry, a fresh client
	// (e.g. every ephemeral-key browser tab) never appears in discovery, loops at
	// 404 forever, and route setup can't even dial the source's own @136. Route to
	// HTTP — but ONLY once the entry carries delegated servers, i.e. POST-session.
	// The pre-session "Initial post entry" (initilizeClientEntry, before any session
	// is dialed) has an EMPTY server set; keeping that a no-op preserves the
	// chicken-egg guard (a PostEntry-over-dmsg with no sessions wedges the serve
	// loop — see the comment below). A real dmsg-disc upserts on this POST, so it
	// creates the entry that the later PutEntry updates keep alive.
	if f.register && entry.Client != nil && len(entry.Client.DelegatedServers) > 0 {
		f.publishedMark(entry.Static)
		return f.http.PostEntry(ctx, entry)
	}
	return f.direct.PostEntry(ctx, entry)
}

// PutEntry delegates to the direct client (which no-ops). Services
// using this fallback wrapper run as direct dmsg clients and are not
// supposed to register themselves in dmsg-discovery — they are
// reachable equally through any dmsg server via the consumer's
// preloaded direct.Client. Routing PutEntry to HTTP caused TD/SD/
// dmsg-disc to publish themselves on every dmsg.Client UpdateInterval
// (5 min default for clients), producing entries with seq numbers
// growing into the hundreds and pointless write traffic against
// dmsg-discovery; consumers gain nothing from those entries because
// the visor's direct.Client already knows the service PK → all-servers
// mapping at startup.
func (f *fallbackDiscClient) PutEntry(ctx context.Context, sk cipher.SecKey, entry *disc.Entry) error {
	if f.register {
		f.publishedMark(entry.Static)
		return f.http.PutEntry(ctx, sk, entry)
	}
	return f.direct.PutEntry(ctx, sk, entry)
}

// DelEntry: registering variant removes from HTTP discovery; service
// variant no-ops via the direct client.
func (f *fallbackDiscClient) DelEntry(ctx context.Context, entry *disc.Entry) error {
	if f.register {
		return f.http.DelEntry(ctx, entry)
	}
	return f.direct.DelEntry(ctx, entry)
}

// AvailableServers delegates to the direct client. This is the BOOT / normal
// session-maintenance path — it must stay fast and never block on the live
// discovery (which isn't reachable until dmsg is up), so it returns the seed set
// the client already holds.
func (f *fallbackDiscClient) AvailableServers(ctx context.Context) ([]*disc.Entry, error) {
	return f.direct.AvailableServers(ctx)
}

// AllServers prefers the LIVE discovery (every registered server), falling back
// to the direct client's seed set only on failure/empty. This is the "maximize
// connectivity now" path (ConnectToAllServers) — not boot — so a live fetch is
// safe and desired. Delegating solely to `direct` pinned a seeded client (the
// wasm/browser edge, which boots from just 2 seed servers) to those seeds, so it
// never learned the rest of the deployment and couldn't rendezvous with peers
// delegated to other servers ("dmsg error 202 - cannot connect to delegated
// server") — "connect to all servers" was a no-op. The discovery's own entry is
// seed-cached, so this dial doesn't recurse.
func (f *fallbackDiscClient) AllServers(ctx context.Context) ([]*disc.Entry, error) {
	if srv, err := f.http.AllServers(ctx); err == nil && len(srv) > 0 {
		return srv, nil
	}
	return f.direct.AllServers(ctx)
}

// AllEntries delegates to direct client
func (f *fallbackDiscClient) AllEntries(ctx context.Context) ([]string, error) {
	return f.direct.AllEntries(ctx)
}

// AllClientsByServer delegates to HTTP client
func (f *fallbackDiscClient) AllClientsByServer(ctx context.Context) (map[string][]*disc.Entry, error) {
	return f.http.AllClientsByServer(ctx)
}

// ClientsByServer delegates to HTTP client
func (f *fallbackDiscClient) ClientsByServer(ctx context.Context, serverPK cipher.PubKey) ([]*disc.Entry, error) {
	return f.http.ClientsByServer(ctx, serverPK)
}

// publishedMark records that this client wrote pk's entry to the discovery.
func (f *fallbackDiscClient) publishedMark(pk cipher.PubKey) {
	f.publishedMx.Lock()
	defer f.publishedMx.Unlock()
	if f.published == nil {
		f.published = map[cipher.PubKey]struct{}{}
	}
	f.published[pk] = struct{}{}
}

// publishedOwn reports whether pk's entry is one this client writes.
func (f *fallbackDiscClient) publishedOwn(pk cipher.PubKey) bool {
	f.publishedMx.Lock()
	defer f.publishedMx.Unlock()
	_, ok := f.published[pk]
	return ok
}

// PQRebind sends a rebind to the live discovery, which holds the binding.
func (f *fallbackDiscClient) PQRebind(ctx context.Context, rebind *pqbinding.Rebind) error {
	r, ok := f.http.(disc.PQRebinder)
	if !ok {
		return errors.New("this discovery client cannot take a pq rebind")
	}
	return r.PQRebind(ctx, rebind)
}

// PQChain reads a key's chain from the live discovery.
func (f *fallbackDiscClient) PQChain(ctx context.Context, pk cipher.PubKey) (*pqbinding.Chain, error) {
	r, ok := f.http.(disc.PQChainReader)
	if !ok {
		return nil, errors.New("this discovery client cannot serve a pq chain")
	}
	return r.PQChain(ctx, pk)
}
