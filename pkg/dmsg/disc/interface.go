// Package disc pkg/dmsg/disc/interface.go c1-net-dmsg
//
// Cross-build EntryReader, EntryWriter and APIClient interfaces, with no tag or net/http so
// js/wasm (TinyGo) can import them.
package disc

import (
	"context"

	"github.com/skycoin/skywire/pkg/cipher"
)

// EntryReader provides read-only access to discovery entries.
type EntryReader interface {
	Entry(context.Context, cipher.PubKey) (*Entry, error)
	AvailableServers(context.Context) ([]*Entry, error)
	AllServers(context.Context) ([]*Entry, error)
}

// EntryWriter provides write access to discovery entries.
type EntryWriter interface {
	PostEntry(context.Context, *Entry) error
	PutEntry(context.Context, cipher.SecKey, *Entry) error
	DelEntry(context.Context, *Entry) error
}

// APIClient implements dmsg discovery API client.
type APIClient interface {
	EntryReader
	EntryWriter
	AllEntries(ctx context.Context) ([]string, error)
	AllClientsByServer(ctx context.Context) (map[string][]*Entry, error)
	ClientsByServer(ctx context.Context, serverPK cipher.PubKey) ([]*Entry, error)
}
