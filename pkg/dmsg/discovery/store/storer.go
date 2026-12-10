// Package store pkg/dmsg/discovery/store/storer.go c1-net-dmsg
package store

import (
	"context"
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

var log = logging.MustGetLogger("store")

var (
	// ErrTooFewArgs is returned on attempt to create a Redis store without passing its URL.
	ErrTooFewArgs = errors.New("too few args")
)

// EntryStore provides basic CRUD for discovery entries.
type EntryStore interface {
	// Entry obtains a single dmsg instance entry.
	Entry(ctx context.Context, staticPubKey cipher.PubKey) (*disc.Entry, error)

	// SetEntry set's an entry.
	// This is unsafe and does not check signature.
	SetEntry(ctx context.Context, entry *disc.Entry, timeout time.Duration) error

	// DelEntry delete's an entry.
	DelEntry(ctx context.Context, staticPubKey cipher.PubKey) error
}

// ServerLister provides server enumeration.
type ServerLister interface {
	// AvailableServers discovers available dmsg servers.
	AvailableServers(ctx context.Context, maxCount int) ([]*disc.Entry, error)

	// AllServers discovers available dmsg servers.
	AllServers(ctx context.Context) ([]*disc.Entry, error)
}

// EntryEnumerator provides bulk entry access.
type EntryEnumerator interface {
	// CountEntries returns numbers of servers and clients.
	CountEntries(ctx context.Context) (int64, int64, error)

	// AllEntries returns all clients PKs.
	AllEntries(ctx context.Context) ([]string, error)

	// AllVisorEntries returns all clients PKs.
	AllVisorEntries(ctx context.Context) ([]string, error)

	// AllClientEntries returns all full client entries.
	AllClientEntries(ctx context.Context) ([]*disc.Entry, error)
}

// UptimeTracker provides integrated uptime tracking for dmsg entries.
type UptimeTracker interface {
	RecordHeartbeat(ctx context.Context, pk cipher.PubKey, version string) error
	GetAllVisorSummaries(ctx context.Context, v2 bool, timeline bool) ([]VisorSummary, error)
	GetDailyTimeline(ctx context.Context, pkHex string, now time.Time) map[string]string
}

// VisorSummary holds a visor's uptime data.
// Format matches the TPD and uptime tracker response.
type VisorSummary struct {
	PK       cipher.PubKey     `json:"pk"`
	Online   bool              `json:"on"`
	Version  string            `json:"version,omitempty"`
	Daily    map[string]string `json:"daily,omitempty"`
	Timeline map[string]string `json:"timeline,omitempty"`
}

// InboxStore keeps dmsg-async inbox records (pkg/dmsg/dmsgasync.Record) as
// the JSON the recipient signed. It does not check them.
type InboxStore interface {
	// SetInbox stores pk's record until ttl passes.
	SetInbox(ctx context.Context, pk cipher.PubKey, record []byte, ttl time.Duration) error
	// Inbox returns pk's record, or disc.ErrKeyNotFound.
	Inbox(ctx context.Context, pk cipher.PubKey) ([]byte, error)
}

// Storer is an interface which allows to implement different kinds of stores
// and choose which one to use in the server
type Storer interface {
	EntryStore
	ServerLister
	EntryEnumerator
	UptimeTracker
	InboxStore

	// PQBinding returns the first pq binding stored for pk, or disc.ErrKeyNotFound.
	PQBinding(ctx context.Context, pk cipher.PubKey) ([]byte, error)
	// PQBindingSetFirst stores record as pk's pq binding unless one is already
	// stored, with no expiry. It returns the binding stored for pk afterwards.
	PQBindingSetFirst(ctx context.Context, pk cipher.PubKey, record []byte) ([]byte, error)
	// PQBindingReplace stores next as pk's binding if current is still stored,
	// and appends record to pk's rebind history, in one atomic step. It
	// reports false, changing nothing, when the stored binding is not current.
	PQBindingReplace(ctx context.Context, pk cipher.PubKey, current, next, record []byte) (bool, error)
	// PQBindingHistory returns pk's rebind records, oldest first.
	PQBindingHistory(ctx context.Context, pk cipher.PubKey) ([][]byte, error)

	// RemoveOldServerEntries check and remove old server entries that left on redis because of unexpected server shutdown
	RemoveOldServerEntries(ctx context.Context) error

	// RemoveStaleClientEntries removes client entries with expired keys from the
	// "clients" set and applies defaultTTL to legacy entries that have no expiration.
	RemoveStaleClientEntries(ctx context.Context, defaultTTL time.Duration) (removed, ttlSet int, err error)
}

// Config configures the Store object.
type Config struct {
	URL      string        // database URI
	Password string        // database password
	Timeout  time.Duration // database entry timeout (0 == none)
	PoolSize int           // redis connection pool size (0 == the client default)
}

// Config defaults.
const (
	DefaultURL     = "redis://localhost:6379"
	DefaultTimeout = time.Minute * 3
)

// DefaultConfig returns a config with default values.
func DefaultConfig() *Config {
	return &Config{
		URL:     DefaultURL,
		Timeout: DefaultTimeout,
	}
}

// NewStore returns an initialized store, name represents which
// store to initialize
func NewStore(ctx context.Context, name string, conf *Config, log *logging.Logger) (Storer, error) {
	if conf == nil {
		conf = DefaultConfig()
	}
	switch name {
	case "mock":
		return NewMock(), nil
	case "redis":
		return newRedis(ctx, conf.URL, conf.Password, conf.Timeout, conf.PoolSize, log)
	default:
		return nil, errors.New("no such store type")
	}
}
