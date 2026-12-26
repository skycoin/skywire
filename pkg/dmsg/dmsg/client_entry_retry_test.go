// Package dmsg pkg/dmsg/dmsg/client_entry_retry_test.go c1-net-dmsg
package dmsg

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// flakyPutDisc fails the first failPuts PutEntry calls and counts attempts. Reads always
// answer.
type flakyPutDisc struct {
	disc.APIClient // unused methods panic if ever called

	mx       sync.Mutex
	entry    *disc.Entry
	failPuts int
	attempts int
}

func (d *flakyPutDisc) Entry(_ context.Context, _ cipher.PubKey) (*disc.Entry, error) {
	d.mx.Lock()
	defer d.mx.Unlock()
	return d.entry, nil
}

func (d *flakyPutDisc) PutEntry(_ context.Context, _ cipher.SecKey, _ *disc.Entry) error {
	d.mx.Lock()
	defer d.mx.Unlock()
	d.attempts++
	if d.attempts <= d.failPuts {
		return errors.New("dmsg error 202 - cannot connect to delegated server")
	}
	return nil
}

func (d *flakyPutDisc) attemptCount() int {
	d.mx.Lock()
	defer d.mx.Unlock()
	return d.attempts
}

// TestUpdateClientEntryLoop_RetriesAfterFailedPublish checks that the backoff retry is not
// dropped by the due gate (#3829, #3168). The 1h interval cannot fire.
func TestUpdateClientEntryLoop_RetriesAfterFailedPublish(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()

	dc := &flakyPutDisc{
		entry:    disc.NewClientEntry(pk, 1, nil),
		failPuts: 2,
	}

	c := new(EntityCommon)
	c.init(pk, sk, dc, logging.MustGetLogger("test"), time.Hour)
	c.sessions[srvPK] = &SessionCommon{rPK: srvPK}

	// A publish landed at some earlier point, so the periodic timer is not
	// due. This is the steady state a session flap runs into.
	c.recordUpdate()
	_, due := c.updateIsDue()
	require.False(t, due, "test setup: the retry must race a not-due timer")

	ctx := t.Context()
	done := make(chan struct{})
	defer close(done)

	go c.updateClientEntryLoop(ctx, done, "dmsg")

	// A session change nudges the loop into its first attempt, which fails.
	c.nudgeEntryUpdate()

	// With 1s and 2s backoff plus the 1s debounce, the third attempt succeeds about 4s in.
	require.Eventually(t, func() bool {
		return dc.attemptCount() >= 3
	}, 20*time.Second, 100*time.Millisecond,
		"loop stopped retrying after a failed publish; the due-gate swallowed the backoff")

	// And the successful attempt is what records the update.
	require.Eventually(t, func() bool {
		c.pushedSrvPKsMx.Lock()
		defer c.pushedSrvPKsMx.Unlock()
		return len(c.lastPushedSrvPKs) == 1
	}, 5*time.Second, 100*time.Millisecond, "successful publish did not record the delegated set")
}

// TestInitilizeClientEntryDoesNotRecordUpdate checks that the initial post, with no
// delegated servers, does not set lastUpdate and delay the real publish.
func TestInitilizeClientEntryDoesNotRecordUpdate(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()

	dc := &flakyPutDisc{entry: disc.NewClientEntry(pk, 1, nil)}

	c := new(EntityCommon)
	c.init(pk, sk, dc, logging.MustGetLogger("test"), time.Hour)

	require.NoError(t, c.initilizeClientEntry(context.Background(), "dmsg", "tcp"))

	_, due := c.updateIsDue()
	require.True(t, due, "the initial post published no delegated servers; it must not count as a registration")
}

// TestUpdateClientEntryLoop_RetriesFailedFirstPublish checks that a failed pre-loop publish
// is retried on backoff, not after a whole updateInterval.
func TestUpdateClientEntryLoop_RetriesFailedFirstPublish(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()

	dc := &flakyPutDisc{entry: disc.NewClientEntry(pk, 1, nil)}

	c := new(EntityCommon)
	c.init(pk, sk, dc, logging.MustGetLogger("test"), time.Hour)
	c.sessions[srvPK] = &SessionCommon{rPK: srvPK}

	ctx := t.Context()
	done := make(chan struct{})
	defer close(done)

	// No update recorded and no nudge: only the loop's own timer can publish.
	go c.updateClientEntryLoop(ctx, done, "dmsg")

	require.Eventually(t, func() bool {
		return dc.attemptCount() >= 1
	}, 10*time.Second, 100*time.Millisecond,
		"loop waited a full updateInterval although nothing was ever published")
}
