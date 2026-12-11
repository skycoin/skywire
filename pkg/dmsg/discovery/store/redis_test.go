//go:build !no_ci

// Package store pkg/dmsg/discovery/store/redis_test.go c1-net-dmsg
package store

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

const redisPassword = ""

// redisURL is the test redis. SKYWIRE_TEST_REDIS_URL moves it off the default port.
var redisURL = cmp.Or(os.Getenv("SKYWIRE_TEST_REDIS_URL"), "redis://localhost:6379")

func TestRedisStoreClientEntry(t *testing.T) {
	ctx := context.TODO()
	log := logging.MustGetLogger("test")
	redis, err := newRedis(ctx, redisURL, redisPassword, 0, 0, log)
	require.NoError(t, err)
	require.NoError(t, redis.(*redisStore).client.FlushDB(ctx).Err())

	pk, sk := cipher.GenerateKeyPair()

	entry := &disc.Entry{
		Static:    pk,
		Timestamp: time.Now().Unix(),
		Client: &disc.Client{
			DelegatedServers: []cipher.PubKey{pk},
		},
		Version:  "0",
		Sequence: 1,
	}
	require.NoError(t, entry.Sign(sk))

	require.NoError(t, redis.SetEntry(ctx, entry, time.Duration(0)))

	res, err := redis.Entry(ctx, pk)
	require.NoError(t, err)
	assert.Equal(t, entry, res)

	entries, err := redis.AvailableServers(ctx, 2)
	require.NoError(t, err)
	assert.Len(t, entries, 0)
}

func TestRedisStoreServerEntry(t *testing.T) {
	ctx := context.TODO()
	log := logging.MustGetLogger("test")
	redis, err := newRedis(ctx, redisURL, redisPassword, 0, 0, log)
	require.NoError(t, err)
	require.NoError(t, redis.(*redisStore).client.FlushDB(ctx).Err())

	pk, sk := cipher.GenerateKeyPair()

	entry := &disc.Entry{
		Static:    pk,
		Timestamp: time.Now().Unix(),
		Server: &disc.Server{
			Address:           "localhost:8080",
			AvailableSessions: 3,
		},
		Version:  "0",
		Sequence: 1,
	}

	require.NoError(t, entry.Sign(sk))

	require.NoError(t, redis.SetEntry(ctx, entry, time.Duration(0)))

	res, err := redis.Entry(ctx, pk)
	require.NoError(t, err)
	assert.Equal(t, entry, res)

	entries, err := redis.AvailableServers(ctx, 2)
	require.NoError(t, err)
	assert.Len(t, entries, 1)

	require.NoError(t, redis.SetEntry(ctx, entry, time.Duration(0)))

	entries, err = redis.AvailableServers(ctx, 2)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}
func TestRedisCountEntries(t *testing.T) {
	ctx := context.TODO()
	log := logging.MustGetLogger("test")
	redis, err := newRedis(ctx, redisURL, redisPassword, 0, 0, log)
	require.NoError(t, err)
	require.NoError(t, redis.(*redisStore).client.FlushDB(ctx).Err())

	pk, sk := cipher.GenerateKeyPair()

	serverEntry := &disc.Entry{
		Static:    pk,
		Timestamp: time.Now().Unix(),
		Server: &disc.Server{
			Address:           "localhost:8080",
			AvailableSessions: 3,
		},
		Version:  "0",
		Sequence: 1,
	}

	require.NoError(t, serverEntry.Sign(sk))

	require.NoError(t, redis.SetEntry(ctx, serverEntry, time.Duration(0)))

	res, err := redis.Entry(ctx, pk)
	require.NoError(t, err)
	assert.Equal(t, serverEntry, res)

	pk, sk = cipher.GenerateKeyPair()
	clientEntry := &disc.Entry{
		Static:    pk,
		Timestamp: time.Now().Unix(),
		Client: &disc.Client{
			DelegatedServers: []cipher.PubKey{pk},
		},
		Version:  "0",
		Sequence: 1,
	}

	require.NoError(t, clientEntry.Sign(sk))

	require.NoError(t, redis.SetEntry(ctx, clientEntry, time.Duration(0)))

	res, err = redis.Entry(ctx, pk)
	require.NoError(t, err)
	assert.Equal(t, clientEntry, res)

	numberOfServers, numberOfClients, err := redis.CountEntries(ctx)
	require.NoError(t, err)
	assert.Equal(t, numberOfServers, int64(1))
	assert.Equal(t, numberOfClients, int64(1))
}

func TestRedisStoreInbox(t *testing.T) {
	ctx := t.Context()
	redis, err := newRedis(ctx, redisURL, redisPassword, 0, 0, log)
	require.NoError(t, err)
	pk, _ := cipher.GenerateKeyPair()

	_, err = redis.Inbox(ctx, pk)
	require.ErrorIs(t, err, disc.ErrKeyNotFound)
	require.NoError(t, redis.SetInbox(ctx, pk, []byte(`{"seq":1}`), time.Minute))
	got, err := redis.Inbox(ctx, pk)
	require.NoError(t, err)
	assert.Equal(t, []byte(`{"seq":1}`), got)
}

func TestRedisStorePQBindingFirstWins(t *testing.T) {
	ctx := t.Context()
	redis, err := newRedis(ctx, redisURL, redisPassword, 0, 0, log)
	require.NoError(t, err)
	pk, _ := cipher.GenerateKeyPair()

	_, err = redis.PQBinding(ctx, pk)
	require.ErrorIs(t, err, disc.ErrKeyNotFound)
	got, err := redis.PQBindingSetFirst(ctx, pk, []byte(`{"n":1}`))
	require.NoError(t, err)
	assert.Equal(t, []byte(`{"n":1}`), got)
	got, err = redis.PQBindingSetFirst(ctx, pk, []byte(`{"n":2}`))
	require.NoError(t, err)
	assert.Equal(t, []byte(`{"n":1}`), got, "the first record stays")
	ttl, err := redis.(*redisStore).client.TTL(ctx, pqBindingKey(pk)).Result()
	require.NoError(t, err)
	assert.Equal(t, time.Duration(-1), ttl, "no expiry")
}

func TestMockStorePQBindingFirstWins(t *testing.T) {
	ctx := t.Context()
	ms := NewMock()
	pk, _ := cipher.GenerateKeyPair()
	_, err := ms.PQBinding(ctx, pk)
	require.ErrorIs(t, err, disc.ErrKeyNotFound)
	got, err := ms.PQBindingSetFirst(ctx, pk, []byte("a"))
	require.NoError(t, err)
	assert.Equal(t, []byte("a"), got)
	got, err = ms.PQBindingSetFirst(ctx, pk, []byte("b"))
	require.NoError(t, err)
	assert.Equal(t, []byte("a"), got)
}

// pqBindingReplaceRace runs n concurrent replaces of the same current binding
// and checks that exactly one wins and is logged.
func pqBindingReplaceRace(t *testing.T, s Storer) {
	ctx := t.Context()
	pk, _ := cipher.GenerateKeyPair()
	_, err := s.PQBindingSetFirst(ctx, pk, []byte("first"))
	require.NoError(t, err)

	ok, err := s.PQBindingReplace(ctx, pk, []byte("not stored"), []byte("x"), []byte("rx"))
	require.NoError(t, err)
	assert.False(t, ok, "a replace of a binding that is not current changes nothing")

	const n = 16
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			ok, err := s.PQBindingReplace(ctx, pk, []byte("first"), fmt.Appendf(nil, "next-%d", i), fmt.Appendf(nil, "record-%d", i))
			assert.NoError(t, err)
			if ok {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), wins.Load())

	stored, err := s.PQBinding(ctx, pk)
	require.NoError(t, err)
	history, err := s.PQBindingHistory(ctx, pk)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.Equal(t, "record-"+strings.TrimPrefix(string(stored), "next-"), string(history[0]))

	// A replay of the winning replace names a binding that is gone.
	ok, err = s.PQBindingReplace(ctx, pk, []byte("first"), []byte("again"), []byte("r"))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestMockStorePQBindingReplace(t *testing.T) {
	pqBindingReplaceRace(t, NewMock())
}

func TestRedisStorePQBindingReplace(t *testing.T) {
	redis, err := newRedis(t.Context(), redisURL, redisPassword, 0, 0, log)
	require.NoError(t, err)
	pqBindingReplaceRace(t, redis)
}

// pqBindingV2Ignored plants a v2 binding and its history under the retired
// keys, as production holds them, and checks that the store neither reads nor
// changes them: the key starts with no binding and takes a v3 one.
func pqBindingV2Ignored(t *testing.T, s Storer, plant func(key string, value []byte, list bool), read func(key string, list bool) []byte) {
	ctx := t.Context()
	pk, _ := cipher.GenerateKeyPair()
	v2Key, v2HistoryKey := "pqbinding:"+pk.Hex(), "pqbinding-history:"+pk.Hex()
	v2 := []byte(`{"label":"skywire-pq-binding-v2"}`)
	plant(v2Key, v2, false)
	plant(v2HistoryKey, []byte(`{"at":1}`), true)

	_, err := s.PQBinding(ctx, pk)
	require.ErrorIs(t, err, disc.ErrKeyNotFound, "a v2 binding is not read")
	history, err := s.PQBindingHistory(ctx, pk)
	require.NoError(t, err)
	require.Empty(t, history, "nor is its history")

	v3 := []byte(`{"label":"skywire-pq-binding-v3"}`)
	got, err := s.PQBindingSetFirst(ctx, pk, v3)
	require.NoError(t, err)
	require.Equal(t, v3, got, "the v2 binding does not count as the first binding")
	ok, err := s.PQBindingReplace(ctx, pk, v3, []byte(`{"n":2}`), []byte(`{"r":1}`))
	require.NoError(t, err)
	require.True(t, ok)

	require.Equal(t, v2, read(v2Key, false), "the v2 record is left as it was")
	require.Equal(t, []byte(`{"at":1}`), read(v2HistoryKey, true))
}

func TestMockStorePQBindingV2Ignored(t *testing.T) {
	ms := NewMock().(*MockStore)
	pqBindingV2Ignored(t, ms,
		func(key string, value []byte, list bool) {
			if list {
				if ms.pqHistory == nil {
					ms.pqHistory = map[string][][]byte{}
				}
				ms.pqHistory[key] = append(ms.pqHistory[key], value)
				return
			}
			if ms.pqRecords == nil {
				ms.pqRecords = map[string][]byte{}
			}
			ms.pqRecords[key] = value
		},
		func(key string, list bool) []byte {
			if list {
				return ms.pqHistory[key][0]
			}
			return ms.pqRecords[key]
		})
}

func TestRedisStorePQBindingV2Ignored(t *testing.T) {
	ctx := t.Context()
	s, err := newRedis(ctx, redisURL, redisPassword, 0, 0, log)
	require.NoError(t, err)
	client := s.(*redisStore).client
	pqBindingV2Ignored(t, s,
		func(key string, value []byte, list bool) {
			if list {
				require.NoError(t, client.RPush(ctx, key, value).Err())
				return
			}
			require.NoError(t, client.Set(ctx, key, value, 0).Err())
		},
		func(key string, list bool) []byte {
			if list {
				v, err := client.LIndex(ctx, key, 0).Bytes()
				require.NoError(t, err)
				return v
			}
			v, err := client.Get(ctx, key).Bytes()
			require.NoError(t, err)
			return v
		})
}
