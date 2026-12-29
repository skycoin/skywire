package agentserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	modelbackend "github.com/skycoin/skycoin-cx-agents/modelbackend-go"
)

var (
	cacheEntriesBucket = []byte("entries")
	cacheCountsBucket  = []byte("counts")
)

// modelCache keeps the 200 replies of model requests in a bbolt file,
// under the key of cacheKey. One store serves the server; a sandbox with
// cache_scope private has its own.
type modelCache struct {
	path string
	db   *bolt.DB
}

// cacheEntry is one stored reply. On disk it is a text header of
// "key value" lines, an empty line, then the request and the reply bytes.
type cacheEntry struct {
	backend string
	model   string
	created time.Time
	status  int
	costUSD float64
	request []byte
	reply   []byte
}

func (e cacheEntry) encode() []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "backend %s\nmodel %s\ncreated %d\nstatus %d\ncost_usd %s\nrequest_bytes %d\n\n",
		e.backend, e.model, e.created.Unix(), e.status, strconv.FormatFloat(e.costUSD, 'f', -1, 64), len(e.request))
	out.Write(e.request)
	out.Write(e.reply)
	return out.Bytes()
}

func cacheEntryDecode(storedBytes []byte) (cacheEntry, error) {
	header, body, found := bytes.Cut(storedBytes, []byte("\n\n"))
	if !found {
		return cacheEntry{}, errors.New("cache entry has no header")
	}
	var e cacheEntry
	requestBytes := 0
	for _, line := range strings.Split(string(header), "\n") {
		key, field, _ := strings.Cut(line, " ")
		switch key {
		case "backend":
			e.backend = field
		case "model":
			e.model = field
		case "created":
			seconds, _ := strconv.ParseInt(field, 10, 64)
			e.created = time.Unix(seconds, 0)
		case "status":
			e.status, _ = strconv.Atoi(field)
		case "cost_usd":
			e.costUSD, _ = strconv.ParseFloat(field, 64)
		case "request_bytes":
			requestBytes, _ = strconv.Atoi(field)
		}
	}
	if requestBytes > len(body) {
		return cacheEntry{}, errors.New("cache entry is cut short")
	}
	e.request = body[:requestBytes]
	e.reply = body[requestBytes:]
	return e, nil
}

func modelCacheOpen(path string) (*modelCache, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("model cache %s: %w", path, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, bucket := range [][]byte{cacheEntriesBucket, cacheCountsBucket} {
			if _, err := tx.CreateBucketIfNotExists(bucket); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &modelCache{path: path, db: db}, nil
}

func (c *modelCache) close() {
	c.db.Close()
}

// cacheKey is the hex SHA-256 of every input of the reply (design 5.2):
// the provider, its endpoint, the model, the reply limit and reasoning the
// forwarded copy carries and the request bytes as the agent sent them.
func cacheKey(backend *backendConfig, model string, maxTokens int, reasoning []byte, body []byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "agent-server model cache 1\n%s\n%s\n%s\n%d\n%s\n", backend.listing.Provider, backend.listing.Upstream, model, maxTokens, reasoning)
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func (c *modelCache) lookup(key string) (cacheEntry, bool, error) {
	var entry cacheEntry
	found := false
	err := c.db.View(func(tx *bolt.Tx) error {
		storedBytes := tx.Bucket(cacheEntriesBucket).Get([]byte(key))
		if storedBytes == nil {
			return nil
		}
		var err error
		entry, err = cacheEntryDecode(storedBytes)
		found = err == nil
		return err
	})
	return entry, found, err
}

func (c *modelCache) store(key string, entry cacheEntry) error {
	return c.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(cacheEntriesBucket).Put([]byte(key), entry.encode())
	})
}

// count adds to a lifetime counter of the store: hits, misses, saved.
func (c *modelCache) count(counterName string, add float64) {
	c.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(cacheCountsBucket)
		var counterValue float64
		if old := bucket.Get([]byte(counterName)); len(old) == 8 {
			counterValue = math.Float64frombits(binary.BigEndian.Uint64(old))
		}
		var encoded [8]byte
		binary.BigEndian.PutUint64(encoded[:], math.Float64bits(counterValue+add))
		return bucket.Put([]byte(counterName), encoded[:])
	})
}

// cacheFor is the store of a sandbox: its own with cache_scope private,
// else the shared one.
func (s *server) cacheFor(sandbox string) (*modelCache, error) {
	found, err := s.sandboxSettingsRead(sandbox)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(s.stateFolder, "cache", "model.bolt")
	if found.getText("cache_scope") == "private" {
		path = filepath.Join(s.sandboxDir(sandbox), "model.bolt")
	}
	s.cachesMu.Lock()
	defer s.cachesMu.Unlock()
	if c := s.caches[path]; c != nil {
		return c, nil
	}
	c, err := modelCacheOpen(path)
	if err != nil {
		return nil, err
	}
	s.caches[path] = c
	return c, nil
}

// modelAnswer answers a model request of a run with the run's cache mode:
// use answers a hit from the store and stores a 200 miss, refresh always
// forwards and replaces the stored 200 reply, off forwards and keeps
// nothing. Only a miss can cost money, so only a miss waits for a cost
// limit. An unusable reply is not kept, since the agent repeats its request.
func (s *server) modelAnswer(r *run, backend *backendConfig, runRecord api.Run, body []byte) (modelbackend.ProviderReply, string, error) {
	maxTokens, reasoning, err := forwardLimits(backend, runRecord)
	if err != nil {
		return modelbackend.ProviderReply{}, "", api.ErrorMake(api.CodeRequestInvalid, "%v", err)
	}
	model := runRecord.Model
	if model == "" {
		model = modelbackend.RequestModel(body)
	}
	key := cacheKey(backend, model, maxTokens, reasoning, body)
	var cache *modelCache
	if runRecord.Cache != api.CacheOff {
		if cache, err = s.cacheFor(runRecord.Sandbox); err != nil {
			return modelbackend.ProviderReply{}, "", err
		}
	}
	if runRecord.Cache == api.CacheUse {
		entry, found, err := cache.lookup(key)
		if err != nil {
			return modelbackend.ProviderReply{}, "", err
		}
		if found && modelbackend.ProviderReplyUsable(entry.status, entry.reply) {
			cache.count("hits", 1)
			cache.count("saved_usd", entry.costUSD)
			return modelbackend.ProviderReply{Status: entry.status, Reply: entry.reply}, cacheHit, nil
		}
	}
	if err := s.costLimitWait(r); err != nil {
		return modelbackend.ProviderReply{}, "", err
	}
	forwarded, err := s.backendForward(backend, runRecord, body)
	if err != nil {
		return modelbackend.ProviderReply{}, "", api.ErrorMake(api.CodeBackendFailed, "backend %s: %v", backend.listing.BackendName, err)
	}
	state := cacheOff
	if cache != nil {
		state = cacheMiss
		cache.count("misses", 1)
		if forwarded.Status == http.StatusOK && modelbackend.ProviderReplyUsable(forwarded.Status, forwarded.Reply) {
			entry := cacheEntry{backend: backend.listing.BackendName, model: model, created: time.Now(), status: forwarded.Status, request: body, reply: forwarded.Reply}
			if usage, _, found := modelbackend.UsageRead(forwarded.Reply); found {
				if price, priced := backend.priceOf(model); priced {
					entry.costUSD = modelbackend.CostUSD(price, usage)
				}
			}
			if err := cache.store(key, entry); err != nil {
				return modelbackend.ProviderReply{}, "", err
			}
		}
	}
	return forwarded, state, nil
}

// cacheStats sums the entries of the shared store.
func (s *server) cacheStats(c *modelCache) (api.Cache, error) {
	answer := api.Cache{Path: c.path}
	err := c.db.View(func(tx *bolt.Tx) error {
		err := tx.Bucket(cacheEntriesBucket).ForEach(func(key, storedBytes []byte) error {
			entry, err := cacheEntryDecode(storedBytes)
			if err != nil {
				return err
			}
			answer.Entries++
			answer.Bytes += int64(len(storedBytes))
			if answer.Oldest.IsZero() || entry.created.Before(answer.Oldest) {
				answer.Oldest = entry.created
			}
			return nil
		})
		counts := tx.Bucket(cacheCountsBucket)
		read := func(counterName string) float64 {
			if storedBytes := counts.Get([]byte(counterName)); len(storedBytes) == 8 {
				return math.Float64frombits(binary.BigEndian.Uint64(storedBytes))
			}
			return 0
		}
		answer.Hits = int64(read("hits"))
		answer.Misses = int64(read("misses"))
		answer.SavedUSD = read("saved_usd")
		return err
	})
	if cacheFileStat, statErr := os.Stat(c.path); statErr == nil {
		answer.FileBytes = cacheFileStat.Size()
	}
	return answer, err
}

func (s *server) sharedCache() (*modelCache, error) {
	path := filepath.Join(s.stateFolder, "cache", "model.bolt")
	s.cachesMu.Lock()
	defer s.cachesMu.Unlock()
	if c := s.caches[path]; c != nil {
		return c, nil
	}
	c, err := modelCacheOpen(path)
	if err != nil {
		return nil, err
	}
	s.caches[path] = c
	return c, nil
}

func (s *server) cacheShow(w http.ResponseWriter, r *http.Request) error {
	c, err := s.sharedCache()
	if err != nil {
		return err
	}
	answer, err := s.cacheStats(c)
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, answer)
}

// cacheClear removes the entries older than -older days (all without it)
// of one backend (all without it).
func (s *server) cacheClear(w http.ResponseWriter, r *http.Request) error {
	query := r.URL.Query()
	var older time.Duration
	if text := query.Get("older"); text != "" {
		days, err := strconv.ParseFloat(text, 64)
		if err != nil || days < 0 {
			return api.ErrorMake(api.CodeRequestInvalid, "older %q is not a number of days", text)
		}
		older = time.Duration(days * float64(24*time.Hour))
	}
	backend := query.Get("backend")
	if backend != "" {
		if _, err := s.backendFind(backend); err != nil {
			return err
		}
	}
	c, err := s.sharedCache()
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-older)
	removed := 0
	err = c.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(cacheEntriesBucket)
		var keys [][]byte
		err := bucket.ForEach(func(key, storedBytes []byte) error {
			entry, err := cacheEntryDecode(storedBytes)
			if err != nil {
				keys = append(keys, append([]byte(nil), key...))
				return nil
			}
			if (backend == "" || entry.backend == backend) && (older == 0 || entry.created.Before(cutoff)) {
				keys = append(keys, append([]byte(nil), key...))
			}
			return nil
		})
		for _, key := range keys {
			if err := bucket.Delete(key); err != nil {
				return err
			}
		}
		removed = len(keys)
		return err
	})
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, api.CacheCleared{Removed: removed})
}
