// Package network pkg/transport/network/wt.go c2-net-transport
//
// WT is a direct visor-to-visor WebTransport transport with a self-signed cert pinned by
// SHA-256. Browsers can dial it but not accept it.
package network

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// wtPath is the HTTP/3 path of the WebTransport endpoint, included in the advertised URL.
const wtPath = "/skywire"

// WTEntry is a peer's WebTransport target, the https:// URL and the SHA-256 hex of its cert.
type WTEntry struct {
	URL      string
	CertHash string
	// CertHashNext is the hash the peer will serve after its next rotation;
	// pinned alongside CertHash. Empty when the peer does not advertise one.
	CertHashNext string
}

// WTTable maps a peer PK to its WebTransport target. SetEntry adds entries at runtime.
type WTTable interface {
	Entry(pk cipher.PubKey) (WTEntry, bool)
	SetEntry(pk cipher.PubKey, e WTEntry)
}

// wtMemoryTable is an in-memory, concurrency-safe WTTable.
type wtMemoryTable struct {
	mu      sync.RWMutex
	entries map[cipher.PubKey]WTEntry
}

// NewWTTable returns an in-memory WTTable seeded with the given entries (may be
// nil for an empty, runtime-populated table).
func NewWTTable(entries map[cipher.PubKey]WTEntry) WTTable {
	if entries == nil {
		entries = make(map[cipher.PubKey]WTEntry)
	}
	return &wtMemoryTable{entries: entries}
}

func (t *wtMemoryTable) Entry(pk cipher.PubKey) (WTEntry, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	e, ok := t.entries[pk]
	return e, ok
}

func (t *wtMemoryTable) SetEntry(pk cipher.PubKey, e WTEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entries[pk] = e
}

// wtClient is the WT-transport implementation of Client. table maps a peer PK to
// its WebTransport endpoint + pinned cert hash.
type wtClient struct {
	*genericClient
	table WTTable

	// ar is the addrresolver.APIClient, `any` for TinyGo. It registers and resolves the WT port
	// and cert hash. Nil in browsers.
	ar any

	// advertised holds the WT listener's public dial info once Start has run
	// (native only); a browser/TinyGo client never serves, so these stay empty.
	advMu              sync.RWMutex
	advertisedURL      string
	advertisedCertHash string // replaced when the certificate rotates

	// sharedQUIC, if set, is the *sharedQUICMux for serving WT on the unified port, `any` to stay
	// off quic-go. Nil means its own socket.
	sharedQUIC any
}

// AdvertisedWT returns the listener's URL and cert hash, empty before Start or on
// non-serving builds.
func (c *wtClient) AdvertisedWT() (url, certHash string) {
	c.advMu.RLock()
	defer c.advMu.RUnlock()
	return c.advertisedURL, c.advertisedCertHash
}

func (c *wtClient) setAdvertised(url, certHash string) {
	c.advMu.Lock()
	c.advertisedURL, c.advertisedCertHash = url, certHash
	c.advMu.Unlock()
}

func newWT(generic *genericClient, table WTTable) Client {
	client := &wtClient{genericClient: generic, table: table}
	client.netType = types.WT
	return client
}

// ErrWTEntryNotFound is returned when the requested PK has no WT entry in the table.
var ErrWTEntryNotFound = errors.New("wt: entry not found in table")

// ErrServeDialOnly is returned by Start on dial-only builds. The manager logs it at Debug, as
// it is expected.
var ErrServeDialOnly = errors.New("transport network is dial-only on this build (serving unsupported)")

// Dial implements Client. It resolves the peer's WT endpoint and cert hash, dials and wraps a
// skywire transport.
func (c *wtClient) Dial(ctx context.Context, rPK cipher.PubKey, rPort uint16) (Transport, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}

	// A table entry wins. Otherwise the AR path resolves the record, trying LAN first when behind
	// the same NAT.
	var conn net.Conn
	var err error
	if e, found := c.tableEntry(rPK); found {
		c.log.Debugf("Dialing WT %v @ %s (table)", rPK, e.URL)
		c.announceDial(types.WT, e.URL)
		conn, err = wtDial(ctx, e.URL, e.CertHash, e.CertHashNext)
	} else {
		conn, err = c.dialResolvedWT(ctx, rPK)
	}
	if err != nil {
		return nil, err
	}

	tp, err := c.initTransport(ctx, conn, rPK, rPort)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return tp, nil
}

// tableEntry returns a configured WT endpoint for rPK, guarding a nil table.
func (c *wtClient) tableEntry(rPK cipher.PubKey) (WTEntry, bool) {
	if c.table == nil {
		return WTEntry{}, false
	}
	return c.table.Entry(rPK)
}
