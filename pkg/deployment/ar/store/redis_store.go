// Package store pkg/deployment/ar/store/redis_store.go c3-net-discovery
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	serviceName = "address-resolver"
)

type redisStore struct {
	client      *redis.Client
	ttl         time.Duration
	getAllCache *getAllCache
}

func newRedisStore(ctx context.Context, addr, password string, poolSize int, ttl time.Duration, logger *logging.Logger) (*redisStore, error) {
	opt, err := redis.ParseURL(addr)
	if err != nil {
		return nil, fmt.Errorf("addr: %w", err)
	}

	opt.Password = password

	if poolSize != 0 {
		opt.PoolSize = poolSize
	}

	opt.MinIdleConns = poolSize / 2          // Keep half the pool warm
	opt.MaxConnAge = 30 * time.Minute        // Max connection lifetime
	opt.PoolTimeout = 10 * time.Second       // Wait up to 10s for connection from pool
	opt.IdleTimeout = 5 * time.Minute        // Close idle connections after 5min
	opt.IdleCheckFrequency = 1 * time.Minute // How often to check for idle connections
	opt.DialTimeout = 5 * time.Second
	opt.ReadTimeout = 5 * time.Second
	opt.WriteTimeout = 5 * time.Second

	redisCl := redis.NewClient(opt)
	context.AfterFunc(ctx, func() { redisCl.Close() }) //nolint:errcheck,gosec

	err = netutil.NewRetrier(logger, netutil.DefaultInitBackoff, netutil.DefaultMaxBackoff, 10, netutil.DefaultFactor).Do(ctx, func() error {
		_, err = redisCl.Ping(ctx).Result()
		return err
	})
	if err != nil {
		return nil, err
	}

	return &redisStore{
		client:      redisCl,
		ttl:         ttl,
		getAllCache: newGetAllCache(defaultGetAllCacheTTL),
	}, nil
}

func (s *redisStore) Bind(ctx context.Context, netType types.Type, pk cipher.PubKey, visorData addrresolver.VisorData) error {
	netType = types.NormalizeType(netType)
	switch netType {
	case types.STCPR, types.SUDPH, types.QUIC, types.WT:
		return s.bindWithIndex(ctx, netType, pk, visorData)
	default:
		return ErrUnknownTransportType
	}
}

func (s *redisStore) DelBind(ctx context.Context, netType types.Type, pk cipher.PubKey) error {
	netType = types.NormalizeType(netType)
	switch netType {
	case types.STCPR, types.SUDPH, types.QUIC, types.WT:
		return s.delBindWithIndex(ctx, netType, pk)
	default:
		return ErrUnknownTransportType
	}
}

func (s *redisStore) Resolve(ctx context.Context, netType types.Type, pk cipher.PubKey) (addrresolver.VisorData, error) {
	netType = types.NormalizeType(netType)
	switch netType {
	case types.STCPR, types.SUDPH, types.QUIC, types.WT:
		key := getKey(string(netType), pk)
		return s.resolve(ctx, key)
	default:
		return addrresolver.VisorData{}, ErrUnknownTransportType
	}
}

func (s *redisStore) GetAll(ctx context.Context, netType types.Type) ([]string, error) {
	netType = types.NormalizeType(netType)
	switch netType {
	case types.STCPR, types.SUDPH, types.QUIC, types.WT:
		if pks, ok := s.getAllCache.Get(netType); ok {
			return pks, nil
		}
		pks, err := s.getAllFromIndex(ctx, netType)
		if err != nil {
			return pks, err
		}
		s.getAllCache.Put(netType, pks)
		return pks, nil
	default:
		return nil, ErrUnknownTransportType
	}
}

func (s *redisStore) resolve(ctx context.Context, key string) (addrresolver.VisorData, error) {
	raw, err := s.client.Get(ctx, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return addrresolver.VisorData{}, ErrNoEntry
		}

		return addrresolver.VisorData{}, err
	}

	var data addrresolver.VisorData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return addrresolver.VisorData{}, err
	}

	return data, nil
}

// bindWithIndex sets the record and indexes it, keeping the other IP family's address.
// Get and Set are not atomic, but the 90s refresh heals a lost update.
func (s *redisStore) bindWithIndex(ctx context.Context, netType types.Type, pk cipher.PubKey, visorData addrresolver.VisorData) error {
	key := getKey(string(netType), pk)
	if existing, err := s.resolve(ctx, key); err == nil {
		if visorData.RemoteAddr == "" && existing.RemoteAddr != "" {
			visorData.RemoteAddr = existing.RemoteAddr
		}
		if visorData.RemoteAddrV6 == "" && existing.RemoteAddrV6 != "" {
			visorData.RemoteAddrV6 = existing.RemoteAddrV6
		}
	}
	raw, err := json.Marshal(visorData)
	if err != nil {
		return err
	}
	pipe := s.client.Pipeline()
	pipe.Set(ctx, key, string(raw), s.ttl)
	pipe.SAdd(ctx, indexKey(string(netType)), pk.String())
	_, err = pipe.Exec(ctx)
	return err
}

// delBindWithIndex deletes the record and removes it from the index so no stale member
// remains.
func (s *redisStore) delBindWithIndex(ctx context.Context, netType types.Type, pk cipher.PubKey) error {
	pipe := s.client.Pipeline()
	pipe.Del(ctx, getKey(string(netType), pk))
	pipe.SRem(ctx, indexKey(string(netType)), pk.String())
	_, err := pipe.Exec(ctx)
	return err
}

// getAllFromIndex lists index members whose key still exists and SREMs stale ones.
// It replaces a SCAN that dominated redis CPU.
func (s *redisStore) getAllFromIndex(ctx context.Context, netType types.Type) ([]string, error) {
	idx := indexKey(string(netType))
	members, err := s.client.SMembers(ctx, idx).Result()
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, nil
	}

	keys := make([]string, len(members))
	for i, m := range members {
		keys[i] = fmt.Sprintf("%s:%s:%s", serviceName, netType, m)
	}

	const existsBatch = 256
	live := make([]string, 0, len(members))
	var stale []any
	for i := 0; i < len(keys); i += existsBatch {
		end := min(i+existsBatch, len(keys))
		batchKeys := keys[i:end]
		batchPKs := members[i:end]
		// Pipeline one EXISTS per key to learn which are missing, as multi-key EXISTS only counts.
		pipe := s.client.Pipeline()
		cmds := make([]*redis.IntCmd, len(batchKeys))
		for j, k := range batchKeys {
			cmds[j] = pipe.Exists(ctx, k)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return live, err
		}
		for j, c := range cmds {
			if c.Val() == 1 {
				live = append(live, batchPKs[j])
			} else {
				stale = append(stale, batchPKs[j])
			}
		}
	}

	if len(stale) > 0 {
		// Clean stale members in the background so the index stays bounded. Use
		// context.Background since the request ctx may already be canceled.
		go func() { //nolint:gosec // intentional bg ctx, see comment above
			removeExpiredScript.Run(context.Background(), s.client, []string{idx}, append([]any{fmt.Sprintf("%s:%s:", serviceName, netType)}, stale...)...) //nolint:errcheck
		}()
	}

	return live, nil
}

// removeExpiredScript takes the members whose key is still gone out of the index. A visor
// may have bound again since they were found stale.
var removeExpiredScript = redis.NewScript(`
for i = 2, #ARGV do
  if redis.call('EXISTS', ARGV[1] .. ARGV[i]) == 0 then redis.call('SREM', KEYS[1], ARGV[i]) end
end
return 0`)

func getKey(kind string, pk cipher.PubKey) string {
	return fmt.Sprintf("%s:%s:%s", serviceName, kind, pk.String())
}

func indexKey(kind string) string {
	return fmt.Sprintf("%s:%s:_index", serviceName, kind)
}
