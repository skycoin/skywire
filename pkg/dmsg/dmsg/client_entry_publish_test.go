// Package dmsg pkg/dmsg/dmsg/client_entry_publish_test.go c1-net-dmsg
package dmsg

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// selfEntryDisc answers Entry() for the client's own PK with delegated servers already
// listed, as a visor's direct-first disc client does.
type selfEntryDisc struct {
	disc.APIClient // unused methods panic if ever called

	mx        sync.Mutex
	selfEntry *disc.Entry
	puts      int
	posts     int
}

func (d *selfEntryDisc) Entry(_ context.Context, _ cipher.PubKey) (*disc.Entry, error) {
	d.mx.Lock()
	defer d.mx.Unlock()
	return d.selfEntry, nil
}

func (d *selfEntryDisc) PutEntry(_ context.Context, _ cipher.SecKey, _ *disc.Entry) error {
	d.mx.Lock()
	defer d.mx.Unlock()
	d.puts++
	return nil
}

func (d *selfEntryDisc) PostEntry(_ context.Context, _ *disc.Entry) error {
	d.mx.Lock()
	defer d.mx.Unlock()
	d.posts++
	return nil
}

func (d *selfEntryDisc) writes() (posts, puts int) {
	d.mx.Lock()
	defer d.mx.Unlock()
	return d.posts, d.puts
}

// TestUpdateClientEntry_FirstPublishIsNotSkipped checks that a client whose read already
// matches still publishes once, since the read can be local synthesis.
func TestUpdateClientEntry_FirstPublishIsNotSkipped(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()

	dc := &selfEntryDisc{
		// The delegated set the client is about to publish — already present.
		selfEntry: disc.NewClientEntry(pk, 1, []cipher.PubKey{srvPK}),
	}

	c := new(EntityCommon)
	c.init(pk, sk, dc, logging.MustGetLogger("test"), time.Minute*5)
	c.sessions[srvPK] = &SessionCommon{rPK: srvPK}

	// Pretend a publish just landed, so the periodic timer cannot force the write and hide the
	// bug.
	c.recordUpdate()
	_, due := c.updateIsDue()
	require.False(t, due, "test setup: the first publish must race a not-due timer")

	done := make(chan struct{})
	require.NoError(t, c.updateClientEntry(context.Background(), done, "visor"))

	_, puts := dc.writes()
	require.Equal(t, 1, puts, "first publish must reach the discovery even when the read shows no delta")

	// Steady state is unchanged: same server set, still not due, no second write.
	// This is the guard that keeps reconnect storms off the discovery.
	require.NoError(t, c.updateClientEntry(context.Background(), done, "visor"))
	_, puts = dc.writes()
	require.Equal(t, 1, puts, "an unchanged server set must not republish before the entry is due")

	// A change in the delegated set publishes again immediately.
	srv2PK, _ := cipher.GenerateKeyPair()
	c.sessions[srv2PK] = &SessionCommon{rPK: srv2PK}
	require.NoError(t, c.updateClientEntry(context.Background(), done, "visor"))
	_, puts = dc.writes()
	require.Equal(t, 2, puts, "a changed server set must republish")
}

// TestUpdateClientEntry_NoSessionsDoesNotForcePublish checks that no first publish is forced
// before a session exists, as an empty set is unreachable.
func TestUpdateClientEntry_NoSessionsDoesNotForcePublish(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()

	dc := &selfEntryDisc{selfEntry: disc.NewClientEntry(pk, 1, nil)}

	c := new(EntityCommon)
	c.init(pk, sk, dc, logging.MustGetLogger("test"), time.Minute*5)
	c.recordUpdate()

	require.NoError(t, c.updateClientEntry(context.Background(), make(chan struct{}), "visor"))
	posts, puts := dc.writes()
	require.Zero(t, puts)
	require.Zero(t, posts)
}
