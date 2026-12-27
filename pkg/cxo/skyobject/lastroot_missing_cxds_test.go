// Pins Index.LastRoot and Container.rootByHash when CXDS no longer holds the bytes for a
// hash the index references. They must return an error and not panic.

package skyobject

import (
	"strings"
	"testing"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

func TestIndex_LastRoot_MissingCXDSBytes_ReturnsError(t *testing.T) {
	// The index points at a root hash whose bytes are gone from CXDS. LastRoot must return an
	// error rather than panic.
	c := getTestContainer()
	defer c.Close() //nolint:errcheck,gosec

	pk, sk := cipher.GenerateKeyPair() //nolint:errcheck,gosec
	if err := c.AddFeed(pk); err != nil {
		t.Fatalf("AddFeed: %v", err)
	}
	up, err := c.Unpack(sk, testRegistry)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	r := &registry.Root{Pub: pk, Nonce: 7}
	if err := c.Save(up, r); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Sanity-check: LastRoot succeeds while CXDS still holds the bytes.
	if got, err := c.LastRoot(pk, r.Nonce); err != nil {
		t.Fatalf("pre-Del LastRoot: unexpected error %v", err)
	} else if got == nil {
		t.Fatalf("pre-Del LastRoot: returned nil with no error")
	} else if got.Hash != r.Hash {
		t.Fatalf("pre-Del LastRoot: got hash %s, want %s", got.Hash.Hex(), r.Hash.Hex())
	}

	// Remove the bytes from both the Cache and CXDS but keep the idx row. Removing from one
	// layer is invisible, because Cache.Get answers from its own map first.
	c.Cache.mx.Lock()
	delete(c.is, r.Hash)
	c.Cache.mx.Unlock()
	if err := c.DB().CXDS().Del(r.Hash); err != nil {
		t.Fatalf("CXDS.Del: %v", err)
	}

	// Post-fix: LastRoot returns an error (the data.ErrNotFound the
	// underlying Get surfaces). Pre-fix this panicked with nil deref.
	got, err := c.LastRoot(pk, r.Nonce)
	if err == nil {
		t.Errorf("LastRoot after CXDS.Del: want non-nil error, got nil")
	}
	if got != nil {
		t.Errorf("LastRoot after CXDS.Del: want nil root, got %+v", got)
	}
}

func TestContainer_RootByHash_MissingCXDSBytes_ReturnsError(t *testing.T) {
	// The exported RootByHash path must also return an error cleanly when the bytes are missing.
	c := getTestContainer()
	defer c.Close() //nolint:errcheck,gosec

	pk, sk := cipher.GenerateKeyPair() //nolint:errcheck,gosec
	if err := c.AddFeed(pk); err != nil {
		t.Fatalf("AddFeed: %v", err)
	}
	up, err := c.Unpack(sk, testRegistry)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	r := &registry.Root{Pub: pk, Nonce: 11}
	if err := c.Save(up, r); err != nil {
		t.Fatalf("Save: %v", err)
	}

	c.Cache.mx.Lock()
	delete(c.is, r.Hash)
	c.Cache.mx.Unlock()
	if err := c.DB().CXDS().Del(r.Hash); err != nil {
		t.Fatalf("CXDS.Del: %v", err)
	}

	got, err := c.RootByHash(r.Hash)
	if err == nil {
		t.Errorf("RootByHash after CXDS.Del: want non-nil error, got nil")
	}
	if got != nil {
		t.Errorf("RootByHash after CXDS.Del: want nil root, got %+v", got)
	}

	// The error should say the hash is missing so it can be searched in logs. Match loosely.
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "not found") {
		// data.ErrNotFound's text is "not found" — relying on the
		// canonical error from the layer below.
		t.Logf("note: RootByHash err = %q (loose check for substring 'not found')", err.Error())
	}
}
