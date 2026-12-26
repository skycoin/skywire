// Package dmsgclient pkg/dmsg/dmsgclient/fallback_disc.go c1-net-dmsg
//
// fallbackDiscClient is free of net/http, so it is untagged and usable by both native and
// TinyGo builds.
package dmsgclient

import (
	"context"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// fallbackDiscClient tries direct client first, falls back to HTTP discovery for unknown entries
type fallbackDiscClient struct {
	direct disc.APIClient
	http   disc.APIClient
	log    *logging.Logger
	// register sends writes to HTTP discovery (visor) instead of the no-op direct client
	// (services). Reads stay direct-first.
	register bool

	// published holds keys this client wrote. Their reads go to live discovery, as updates from
	// the sequence-0 seed are refused.
	publishedMx sync.Mutex
	published   map[cipher.PubKey]struct{}
}

// NewFallbackDiscClient creates a client that reads direct first, then HTTP. Writes no-op,
// for services that do not register.
func NewFallbackDiscClient(direct, http disc.APIClient, log *logging.Logger) disc.APIClient {
	return &fallbackDiscClient{
		direct: direct,
		http:   http,
		log:    log,
	}
}

// NewRegisteringFallbackDiscClient is the visor variant, reading direct-first and writing to
// HTTP, so one client both registers and resolves seeds.
func NewRegisteringFallbackDiscClient(direct, http disc.APIClient, log *logging.Logger) disc.APIClient {
	return &fallbackDiscClient{
		direct:   direct,
		http:     http,
		log:      log,
		register: true,
	}
}

// Entry tries the direct client, then HTTP. A server seed also asks live discovery, since a
// folded visor (#4787) is a client under the same PK too.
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

// PostEntry no-ops via the direct client before sessions exist, or posting over dmsg blocks
// the serve loop. PutEntry registers afterwards.
func (f *fallbackDiscClient) PostEntry(ctx context.Context, entry *disc.Entry) error {
	// A registering client creates its first entry by PostEntry. Do so only with delegated
	// servers, as posting before any session wedges the serve loop.
	if f.register && entry.Client != nil && len(entry.Client.DelegatedServers) > 0 {
		f.publishedMark(entry.Static)
		return f.http.PostEntry(ctx, entry)
	}
	return f.direct.PostEntry(ctx, entry)
}

// PutEntry goes to the direct client (no-op), as services must not register and doing so
// only causes write traffic.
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

// AvailableServers returns the seed set, since it runs at boot and must not block on live
// discovery.
func (f *fallbackDiscClient) AvailableServers(ctx context.Context) ([]*disc.Entry, error) {
	return f.direct.AvailableServers(ctx)
}

// AllServers prefers live discovery, else the seeds, or a seeded client never learns other
// servers and gets "dmsg error 202".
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
