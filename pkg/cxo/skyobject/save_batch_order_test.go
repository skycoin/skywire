package skyobject

import (
	"errors"
	"testing"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// A Root saved inside a batch is indexed only once the batch commits. A kill
// or a rollback before then must not leave a Root whose objects are not stored.
func TestSave_InBatchIndexesTheRootAfterCommit(t *testing.T) {
	c := getTestContainer()
	defer c.Close() //nolint:errcheck,gosec

	pk, sk := cipher.GenerateKeyPair()
	if err := c.AddFeed(pk); err != nil {
		t.Fatal(err)
	}
	save := func(fail bool) error {
		return c.WithBatch(func() error {
			up, err := c.Unpack(sk, testRegistry)
			if err != nil {
				return err
			}
			if err := c.Save(up, &registry.Root{Pub: pk, Nonce: 1}); err != nil {
				return err
			}
			if _, err := c.LastRootSeq(pk, 1); !errors.Is(err, data.ErrNoSuchHead) && !errors.Is(err, data.ErrNotFound) {
				t.Errorf("Root indexed before its batch committed: %v", err)
			}
			if fail {
				return errors.New("rolled back")
			}
			return nil
		})
	}

	if err := save(true); err == nil {
		t.Fatal("the failed batch returned no error")
	}
	if _, err := c.LastRootSeq(pk, 1); err == nil {
		t.Fatal("a rolled back batch left its Root indexed")
	}
	if err := save(false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.LastRoot(pk, 1); err != nil {
		t.Fatalf("committed Root: %v", err)
	}
}
