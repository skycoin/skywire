// Checks that memoryCXDS.Del removes the map entry, since the counters can look right
// while the bytes leak.

package cxds

import (
	"crypto/sha256"
	"strconv"
	"testing"
)

func TestMemoryCXDS_Del_FreesMapEntry(t *testing.T) {
	ds := NewMemoryCXDS().(*memoryCXDS)
	defer ds.Close() //nolint:errcheck,gosec

	key := sha256.Sum256([]byte("a"))
	val := []byte("hello")

	if _, err := ds.Set(key, val, 1); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := len(ds.kvs); got != 1 {
		t.Fatalf("post-Set: map len = %d, want 1", got)
	}

	if err := ds.Del(key); err != nil {
		t.Fatalf("Del: %v", err)
	}

	// Del must drop the entry from the backing map, not only the counters.
	if got := len(ds.kvs); got != 0 {
		t.Errorf("post-Del: map len = %d, want 0 (entry leak — bytes are still pinned in m.kvs)", got)
	}
	if all, used := ds.Amount(); all != 0 || used != 0 {
		t.Errorf("post-Del: Amount = (%d, %d), want (0, 0)", all, used)
	}
	if all, used := ds.Volume(); all != 0 || used != 0 {
		t.Errorf("post-Del: Volume = (%d, %d), want (0, 0)", all, used)
	}
}

func TestMemoryCXDS_Del_RepeatedSetDel_DoesNotGrow(t *testing.T) {
	// Mimics Publisher.runCleanup deleting each rc==0 orphan after every publish.
	ds := NewMemoryCXDS().(*memoryCXDS)
	defer ds.Close() //nolint:errcheck,gosec

	const cycles = 1000
	for i := range cycles {
		key := sha256.Sum256([]byte("k-" + strconv.Itoa(i)))
		val := []byte("payload-" + strconv.Itoa(i))
		if _, err := ds.Set(key, val, 1); err != nil {
			t.Fatalf("Set #%d: %v", i, err)
		}
		if err := ds.Del(key); err != nil {
			t.Fatalf("Del #%d: %v", i, err)
		}
	}

	if got := len(ds.kvs); got != 0 {
		t.Errorf("after %d Set+Del cycles: map len = %d, want 0 (heap leak — every Del leaves the entry behind)", cycles, got)
	}
	if all, used := ds.Amount(); all != 0 || used != 0 {
		t.Errorf("after %d cycles: Amount = (%d, %d), want (0, 0)", cycles, all, used)
	}
}

func TestMemoryCXDS_Del_AbsentKey_NoOp(t *testing.T) {
	// Del of a never-Set key must not change state or panic.
	ds := NewMemoryCXDS().(*memoryCXDS)
	defer ds.Close() //nolint:errcheck,gosec

	key := sha256.Sum256([]byte("never-set"))
	if err := ds.Del(key); err != nil {
		t.Fatalf("Del of absent key: unexpected error %v", err)
	}
	if got := len(ds.kvs); got != 0 {
		t.Errorf("after Del of absent key: map len = %d, want 0", got)
	}
	if all, used := ds.Amount(); all != 0 || used != 0 {
		t.Errorf("after Del of absent key: Amount = (%d, %d), want (0, 0)", all, used)
	}
}
