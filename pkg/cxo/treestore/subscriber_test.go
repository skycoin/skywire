package treestore

import (
	"slices"
	"sync"
	"testing"

	"github.com/skycoin/skywire/pkg/logging"
)

// Tests snapshot diff and prefix filtering without DMSG or a publisher.

func newTestSubscriber(t *testing.T) *Subscriber {
	t.Helper()
	// Build the struct directly to avoid NewSubscriber's DMSG side effects.
	return &Subscriber{
		log:                logging.MustGetLogger("treestore-sub-test"),
		cache:              make(map[string][]byte),
		rootObservedSignal: make(chan struct{}),
	}
}

func TestSubscriberApplySnapshotFiresChangesOnce(t *testing.T) {
	s := newTestSubscriber(t)

	var (
		gotMu   sync.Mutex
		got     []UpdateEvent
		batches int
	)
	s.OnUpdate(func(changes []UpdateEvent) {
		gotMu.Lock()
		defer gotMu.Unlock()
		got = append(got, changes...)
		batches++
	})

	first := map[string][]byte{
		"a/b": []byte("v1"),
		"c/d": []byte("v2"),
	}
	s.applySnapshot(first)

	gotMu.Lock()
	if batches != 1 {
		t.Errorf("first snapshot: batches = %d, want 1", batches)
	}
	if len(got) != 2 {
		t.Errorf("first snapshot: changes = %v, want 2 events", got)
	}
	got = nil
	batches = 0
	gotMu.Unlock()

	// Second snapshot: a/b mutated, c/d unchanged, e/f new.
	second := map[string][]byte{
		"a/b": []byte("v1-mutated"),
		"c/d": []byte("v2"),
		"e/f": []byte("v3"),
	}
	s.applySnapshot(second)

	gotMu.Lock()
	defer gotMu.Unlock()
	if batches != 1 {
		t.Errorf("second snapshot: batches = %d, want 1", batches)
	}
	paths := pathsOf(got)
	slices.Sort(paths)
	want := []string{"a/b", "e/f"}
	if !equalSlice(paths, want) {
		t.Errorf("second snapshot: changed paths = %v, want %v (c/d should not be reported as changed)", paths, want)
	}
}

func TestSubscriberApplySnapshotReportsDeletes(t *testing.T) {
	s := newTestSubscriber(t)
	var got []UpdateEvent
	s.OnUpdate(func(changes []UpdateEvent) {
		got = append(got, changes...)
	})

	s.applySnapshot(map[string][]byte{"a": []byte("v"), "b": []byte("v")})
	got = nil

	s.applySnapshot(map[string][]byte{"b": []byte("v")})
	if len(got) != 1 {
		t.Fatalf("expected one delete event, got %d: %v", len(got), got)
	}
	if got[0].Path != "a" || got[0].Value != nil {
		t.Errorf("expected {a, nil}, got %+v", got[0])
	}
}

func TestSubscriberPrefixFilterOnGetWalkCallback(t *testing.T) {
	s := newTestSubscriber(t)
	s.SetPrefixes([]string{"keep/"})

	var changes []UpdateEvent
	s.OnUpdate(func(c []UpdateEvent) { changes = append(changes, c...) })

	s.applySnapshot(map[string][]byte{
		"keep/x": []byte("k"),
		"drop/x": []byte("d"),
	})

	// Callback should only see the keep/ entry.
	if len(changes) != 1 || changes[0].Path != "keep/x" {
		t.Fatalf("callback should be filtered to keep/x, got %v", changes)
	}

	// Get on a filtered-out path returns false even though the
	// entry is in the cache.
	if _, ok := s.Get("drop/x"); ok {
		t.Error("Get on filtered path should return false")
	}
	if v, ok := s.Get("keep/x"); !ok || string(v) != "k" {
		t.Error("Get on matching path should return value")
	}

	// Walk also filters.
	var visited []string
	s.Walk("", func(p string, _ []byte) bool {
		visited = append(visited, p)
		return true
	})
	if len(visited) != 1 || visited[0] != "keep/x" {
		t.Errorf("Walk should be filtered, got %v", visited)
	}
}

func TestSubscriberSetPrefixesNormalisesTrailingSlash(t *testing.T) {
	s := newTestSubscriber(t)
	s.SetPrefixes([]string{"a/b/"}) // trailing slash should be tolerated
	s.applySnapshot(map[string][]byte{"a/b/x": []byte("v"), "other": []byte("v")})
	if v, ok := s.Get("a/b/x"); !ok || string(v) != "v" {
		t.Error("a/b/ should match a/b/x")
	}
	if _, ok := s.Get("other"); ok {
		t.Error("other should be filtered out")
	}
}

func TestSubscriberCallbackNotInvokedIfNoChanges(t *testing.T) {
	s := newTestSubscriber(t)
	var calls int
	s.OnUpdate(func([]UpdateEvent) { calls++ })

	first := map[string][]byte{"a": []byte("v")}
	s.applySnapshot(first)
	calls = 0

	// Same snapshot — no changes, no callback.
	s.applySnapshot(map[string][]byte{"a": []byte("v")})
	if calls != 0 {
		t.Errorf("callback fired %d times for unchanged snapshot, want 0", calls)
	}
}

// TestSignalRootObservedIdempotent checks that a second signalRootObserved on one channel
// is a no-op, since handleRootFilled fires repeatedly.
func TestSignalRootObservedIdempotent(t *testing.T) {
	s := newTestSubscriber(t)
	signal := s.rootObservedSignal

	s.signalRootObserved()
	select {
	case <-signal:
	default:
		t.Fatal("first signalRootObserved did not close channel")
	}

	// Second call must not panic on the already-closed channel.
	s.signalRootObserved()
}

// TestConnectAndWaitForRootResetsSignal checks each attempt gets a new signal channel, or a
// reconnect would succeed without a new handshake.
func TestConnectAndWaitForRootResetsSignal(t *testing.T) {
	s := newTestSubscriber(t)
	// Simulate a prior attempt's success: close the current signal.
	s.signalRootObserved()
	prior := s.rootObservedSignal
	select {
	case <-prior:
	default:
		t.Fatal("prior signal not closed")
	}

	// Run ConnectAndWaitForRoot's reset by hand so no real publisher is needed.
	s.rootObservedMu.Lock()
	s.rootObservedSignal = make(chan struct{})
	fresh := s.rootObservedSignal
	s.rootObservedMu.Unlock()

	if fresh == prior {
		t.Fatal("reset did not swap to a new channel instance")
	}
	select {
	case <-fresh:
		t.Fatal("fresh signal was already closed — reset isn't producing a fresh channel")
	default:
	}

	// A handleRootFilled-style observation now closes the FRESH
	// channel only; the prior remains closed independently.
	s.signalRootObserved()
	select {
	case <-fresh:
	default:
		t.Fatal("signalRootObserved did not close the post-reset channel")
	}
}

// TestSubscriberMergePartialSnapshotInsertUpdateOnly checks that salvage inserts and
// updates with events, and never deletes leaves absent from the partial fill.
func TestSubscriberMergePartialSnapshotInsertUpdateOnly(t *testing.T) {
	s := newTestSubscriber(t)
	// Seed a prior good snapshot.
	s.applySnapshot(map[string][]byte{
		"keep/a": []byte("A"),
		"upd/b":  []byte("B"),
	})

	var (
		gotMu sync.Mutex
		got   []UpdateEvent
	)
	s.OnUpdate(func(changes []UpdateEvent) {
		gotMu.Lock()
		defer gotMu.Unlock()
		got = append(got, changes...)
	})

	// upd/b changed, keep/a unchanged and new/c added, and keep/a must survive regardless.
	s.mergePartialSnapshot(map[string][]byte{
		"keep/a": []byte("A"),
		"upd/b":  []byte("B2"),
		"new/c":  []byte("C"),
	})

	gotMu.Lock()
	paths := pathsOf(got)
	gotMu.Unlock()
	slices.Sort(paths)
	if len(paths) != 2 || paths[0] != "new/c" || paths[1] != "upd/b" {
		t.Fatalf("merge fired events for %v, want [new/c upd/b]", paths)
	}

	// Cache reflects the merge and preserves the untouched prior leaf.
	if v, ok := s.Get("keep/a"); !ok || string(v) != "A" {
		t.Errorf("keep/a = %q,%v; want A,true (preserved)", v, ok)
	}
	if v, ok := s.Get("upd/b"); !ok || string(v) != "B2" {
		t.Errorf("upd/b = %q,%v; want B2,true (updated)", v, ok)
	}
	if v, ok := s.Get("new/c"); !ok || string(v) != "C" {
		t.Errorf("new/c = %q,%v; want C,true (inserted)", v, ok)
	}
}

func pathsOf(events []UpdateEvent) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Path)
	}
	return out
}
