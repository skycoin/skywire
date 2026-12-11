// Package store pkg/dmsg/discovery/store/testing.go c1-net-dmsg
package store

import (
	"bytes"
	"context"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// MockStore implements a storer mock
type MockStore struct {
	mLock       sync.RWMutex
	serversLock sync.RWMutex
	m           map[string][]byte
	servers     map[string][]byte
	inboxes     map[cipher.PubKey]mockInbox
	// pqRecords and pqHistory are keyed like the redis keys, by pqBindingKey
	// and pqBindingHistoryKey.
	pqRecords map[string][]byte
	pqHistory map[string][][]byte
}

type mockInbox struct {
	record  []byte
	expires time.Time
}

// SetInbox implements InboxStore.
func (ms *MockStore) SetInbox(_ context.Context, pk cipher.PubKey, record []byte, ttl time.Duration) error {
	ms.mLock.Lock()
	defer ms.mLock.Unlock()
	if ms.inboxes == nil {
		ms.inboxes = map[cipher.PubKey]mockInbox{}
	}
	ms.inboxes[pk] = mockInbox{record: append([]byte(nil), record...), expires: time.Now().Add(ttl)}
	return nil
}

// Inbox implements InboxStore.
func (ms *MockStore) Inbox(_ context.Context, pk cipher.PubKey) ([]byte, error) {
	ms.mLock.RLock()
	defer ms.mLock.RUnlock()
	in, ok := ms.inboxes[pk]
	if !ok || time.Now().After(in.expires) {
		return nil, disc.ErrKeyNotFound
	}
	return in.record, nil
}

func (ms *MockStore) setEntry(staticPubKey string, payload []byte) {
	ms.mLock.Lock()
	defer ms.mLock.Unlock()

	ms.m[staticPubKey] = payload
}

func (ms *MockStore) delEntry(staticPubKey string) {
	ms.mLock.Lock()
	defer ms.mLock.Unlock()
	delete(ms.m, staticPubKey)
}

func (ms *MockStore) entry(staticPubkey string) ([]byte, bool) {
	ms.mLock.RLock()
	defer ms.mLock.RUnlock()

	e, ok := ms.m[staticPubkey]

	return e, ok
}

func (ms *MockStore) setServer(staticPubKey string, payload []byte) {
	ms.serversLock.Lock()
	defer ms.serversLock.Unlock()

	ms.servers[staticPubKey] = payload
}

// NewMock returns a mock storer.
func NewMock() Storer {
	return &MockStore{
		m:       map[string][]byte{},
		servers: map[string][]byte{},
	}
}

// Entry implements Storer Entry method for MockStore
func (ms *MockStore) Entry(_ context.Context, staticPubKey cipher.PubKey) (*disc.Entry, error) {
	payload, ok := ms.entry(staticPubKey.Hex())
	if !ok {
		return nil, disc.ErrKeyNotFound
	}

	var entry disc.Entry

	// Should not be necessary to check for errors since we control the serialization to JSON`
	err := json.Unmarshal(payload, &entry)
	if err != nil {
		return nil, disc.ErrUnexpected
	}

	// No signature check here, as in the redis store: the API verified it on
	// write and then set Server.ServerType, which the signature does not cover.
	return &entry, nil
}

// SetEntry implements Storer SetEntry method for MockStore
func (ms *MockStore) SetEntry(_ context.Context, entry *disc.Entry, _ time.Duration) error {
	payload, err := json.Marshal(entry)
	if err != nil {
		return disc.ErrUnexpected
	}

	ms.setEntry(entry.Static.Hex(), payload)

	if entry.Server != nil {
		ms.setServer(entry.Static.Hex(), payload)
	}

	return nil
}

// DelEntry implements Storer DelEntry method for MockStore
func (ms *MockStore) DelEntry(_ context.Context, staticPubKey cipher.PubKey) error {
	ms.delEntry(staticPubKey.Hex())
	return nil
}

// RemoveOldServerEntries implements Storer RemoveOldServerEntries method for MockStore
func (ms *MockStore) RemoveOldServerEntries(_ context.Context) error {
	return nil
}

// RemoveStaleClientEntries implements Storer for MockStore (no-op).
func (ms *MockStore) RemoveStaleClientEntries(_ context.Context, _ time.Duration) (int, int, error) {
	return 0, 0, nil
}

// Clear its a mock-only method to clear the mock store data
func (ms *MockStore) Clear() {
	ms.m = map[string][]byte{}
	ms.servers = map[string][]byte{}
}

// AvailableServers implements Storer AvailableServers method for MockStore
func (ms *MockStore) AvailableServers(_ context.Context, _ int) ([]*disc.Entry, error) {
	entries := make([]*disc.Entry, 0)

	ms.serversLock.RLock()
	defer ms.serversLock.RUnlock()

	servers := arrayFromMap(ms.servers)
	for _, entryString := range servers {
		var e disc.Entry

		err := json.Unmarshal(entryString, &e)
		if err != nil {
			return nil, disc.ErrUnexpected
		}

		entries = append(entries, &e)
	}

	return entries, nil
}

// AllServers implements Storer AllServers method for MockStore
func (ms *MockStore) AllServers(_ context.Context) ([]*disc.Entry, error) {
	entries := make([]*disc.Entry, 0)

	ms.serversLock.RLock()
	defer ms.serversLock.RUnlock()

	servers := arrayFromMap(ms.servers)
	for _, entryString := range servers {
		var e disc.Entry

		err := json.Unmarshal(entryString, &e)
		if err != nil {
			return nil, disc.ErrUnexpected
		}

		entries = append(entries, &e)
	}

	return entries, nil
}

// CountEntries implements Storer CountEntries method for MockStore
func (ms *MockStore) CountEntries(_ context.Context) (int64, int64, error) {
	var numberOfServers int64
	var numberOfClients int64
	ms.serversLock.RLock()
	defer ms.serversLock.RUnlock()

	servers := arrayFromMap(ms.servers)
	for _, entryString := range servers {
		var e disc.Entry

		err := json.Unmarshal(entryString, &e)
		if err != nil {
			return numberOfServers, numberOfClients, disc.ErrUnexpected

		}

		if e.Server != nil {
			numberOfServers++
		}
		if e.Client != nil {
			numberOfClients++
		}
	}
	return numberOfServers, numberOfClients, disc.ErrUnexpected
}

func arrayFromMap(m map[string][]byte) [][]byte {
	entries := make([][]byte, 0)

	for _, value := range m {
		buf := make([]byte, len(value))

		copy(buf, value)

		entries = append(entries, buf)
	}

	return entries
}

// AllEntries implements Storer CountEntries method for MockStore
func (ms *MockStore) AllEntries(_ context.Context) ([]string, error) {
	entries := []string{}

	ms.mLock.RLock()
	defer ms.mLock.RUnlock()

	clients := arrayFromMap(ms.m)
	for _, entryString := range clients {
		var e disc.Entry

		err := json.Unmarshal(entryString, &e)
		if err != nil {
			return nil, disc.ErrUnexpected
		}

		entries = append(entries, e.String())
	}
	return entries, nil
}

// AllVisorEntries implements Storer CountEntries method for MockStore
func (ms *MockStore) AllVisorEntries(_ context.Context) ([]string, error) {
	entries := []string{}

	ms.mLock.RLock()
	defer ms.mLock.RUnlock()

	clients := arrayFromMap(ms.m)
	for _, entryString := range clients {
		var e disc.Entry

		err := json.Unmarshal(entryString, &e)
		if err != nil {
			return nil, disc.ErrUnexpected
		}

		entries = append(entries, e.String())
	}
	return entries, nil
}

// AllClientEntries implements Storer AllClientEntries method for MockStore
func (ms *MockStore) AllClientEntries(_ context.Context) ([]*disc.Entry, error) {
	ms.mLock.RLock()
	defer ms.mLock.RUnlock()

	var entries []*disc.Entry
	for _, payload := range ms.m {
		var e disc.Entry
		if err := json.Unmarshal(payload, &e); err != nil {
			return nil, disc.ErrUnexpected
		}
		if e.Client != nil {
			entries = append(entries, &e)
		}
	}
	return entries, nil
}

func (ms *MockStore) RecordHeartbeat(_ context.Context, _ cipher.PubKey, _ string) error {
	return nil
}

func (ms *MockStore) GetAllVisorSummaries(_ context.Context, _ bool, _ bool) ([]VisorSummary, error) {
	return []VisorSummary{}, nil
}

func (ms *MockStore) GetDailyTimeline(_ context.Context, _ string, _ time.Time) map[string]string {
	return nil
}

// PQBinding implements Storer.
func (ms *MockStore) PQBinding(_ context.Context, pk cipher.PubKey) ([]byte, error) {
	ms.mLock.RLock()
	defer ms.mLock.RUnlock()
	b, ok := ms.pqRecords[pqBindingKey(pk)]
	if !ok {
		return nil, disc.ErrKeyNotFound
	}
	return b, nil
}

// PQBindingSetFirst implements Storer.
func (ms *MockStore) PQBindingSetFirst(_ context.Context, pk cipher.PubKey, record []byte) ([]byte, error) {
	ms.mLock.Lock()
	defer ms.mLock.Unlock()
	if b, ok := ms.pqRecords[pqBindingKey(pk)]; ok {
		return b, nil
	}
	if ms.pqRecords == nil {
		ms.pqRecords = map[string][]byte{}
	}
	ms.pqRecords[pqBindingKey(pk)] = bytes.Clone(record)
	return record, nil
}

// PQBindingReplace implements Storer.
func (ms *MockStore) PQBindingReplace(_ context.Context, pk cipher.PubKey, current, next, record []byte) (bool, error) {
	ms.mLock.Lock()
	defer ms.mLock.Unlock()
	if !bytes.Equal(ms.pqRecords[pqBindingKey(pk)], current) {
		return false, nil
	}
	ms.pqRecords[pqBindingKey(pk)] = bytes.Clone(next)
	if ms.pqHistory == nil {
		ms.pqHistory = map[string][][]byte{}
	}
	ms.pqHistory[pqBindingHistoryKey(pk)] = append(ms.pqHistory[pqBindingHistoryKey(pk)], bytes.Clone(record))
	return true, nil
}

// PQBindingHistory implements Storer.
func (ms *MockStore) PQBindingHistory(_ context.Context, pk cipher.PubKey) ([][]byte, error) {
	ms.mLock.RLock()
	defer ms.mLock.RUnlock()
	return append([][]byte(nil), ms.pqHistory[pqBindingHistoryKey(pk)]...), nil
}
