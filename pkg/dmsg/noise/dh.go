// Package noise pkg/dmsg/noise/dh.go c1-net-dmsg
package noise

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/flynn/noise"
	"github.com/skycoin/skycoin/src/cipher"
	secp256k1 "github.com/skycoin/skycoin/src/cipher/secp256k1-go"
)

// keypairPool holds ephemeral handshake keypairs generated in the background, using secp256k1
// directly to skip cipher's costly extra validation.
var keypairPool = func() chan noise.DHKey {
	ch := make(chan noise.DHKey, keypairPoolSize)
	for range keypairGenerators {
		go func() {
			for {
				ch <- generateDHKey()
			}
		}()
	}
	return ch
}()

// generateDHKey retries the rare panic from secp256k1's self-test on certain random keys,
// seen on Windows, which would otherwise crash the process.
func generateDHKey() noise.DHKey {
	for {
		if key, ok := tryGenerateDHKey(); ok {
			return key
		}
	}
}

func tryGenerateDHKey() (key noise.DHKey, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			ok = false
		}
	}()
	pub, sec := secp256k1.GenerateKeyPair()
	return noise.DHKey{Private: sec, Public: pub}, true
}

// Secp256k1 implements `noise.DHFunc`. The zero value computes every DH. One built by New
// caches the static-static DH.
type Secp256k1 struct {
	staticSK   []byte
	peerStatic []byte
}

// GenerateKeypair helps to implement `noise.DHFunc`.
func (Secp256k1) GenerateKeypair(_ io.Reader) (noise.DHKey, error) {
	return <-keypairPool, nil
}

// dhCache memoizes only the static-static DH by (sk, pk). Ephemeral DHs never repeat, would
// evict those entries and provide forward secrecy.
const dhCacheMax = 4096 // ~ (65 + 33) * 4096 ≈ 400 KB worst case

// dhCacheKey packs the 33 byte pk and 32 byte sk into a comparable array.
type dhCacheKey [65]byte

var (
	dhCacheMu sync.RWMutex
	dhCache   = make(map[dhCacheKey][33]byte, dhCacheMax)

	dhCacheHits      atomic.Uint64
	dhCacheMisses    atomic.Uint64
	dhCacheEvictions atomic.Uint64
)

func makeDHKey(sk, pk []byte) dhCacheKey {
	var k dhCacheKey
	copy(k[:33], pk)
	copy(k[33:], sk)
	return k
}

// DH helps to implement `noise.DHFunc`.
func (d Secp256k1) DH(sk, pk []byte) ([]byte, error) {
	static := len(d.staticSK) > 0 && bytes.Equal(sk, d.staticSK) && bytes.Equal(pk, d.peerStatic)
	if !static {
		return ecdh(sk, pk)
	}
	k := makeDHKey(sk, pk)
	dhCacheMu.RLock()
	cached, hit := dhCache[k]
	dhCacheMu.RUnlock()
	if hit {
		dhCacheHits.Add(1)
		out := make([]byte, 33)
		copy(out, cached[:])
		return out, nil
	}
	dhCacheMisses.Add(1)
	out, err := ecdh(sk, pk)
	if err != nil {
		return nil, err
	}

	var entry [33]byte
	copy(entry[:], out)
	dhCacheMu.Lock()
	if len(dhCache) >= dhCacheMax {
		// Evict a random entry, using Go's random map order as a cheap approximation of LRU.
		for k0 := range dhCache {
			delete(dhCache, k0)
			break
		}
		dhCacheEvictions.Add(1)
	}
	dhCache[k] = entry
	dhCacheMu.Unlock()
	return out, nil
}

// ecdh is cipher.ECDH without its extra pubkey check. secp256k1.ECDH validates the keys
// itself, which it must against off-curve points.
func ecdh(sk, pk []byte) ([]byte, error) {
	if len(sk) != 32 || len(pk) != 33 {
		return nil, fmt.Errorf("noise DH: bad key length (sk %d, pk %d)", len(sk), len(pk))
	}
	shared := secp256k1.ECDH(pk, sk)
	if shared == nil {
		// flynn/noise's DHFunc returns an error — surface it as a
		// handshake failure instead of panicking on a malformed peer key.
		return nil, errors.New("noise DH: ECDH failed: invalid key")
	}
	h := cipher.SumSHA256(shared)
	out := make([]byte, 33)
	copy(out, h[:])
	return out, nil
}

// CacheStats is a snapshot of the DH cache counters. Evictions counts each dropped entry.
type CacheStats struct {
	Hits      uint64
	Misses    uint64
	Evictions uint64
	Size      int
	Capacity  int
}

// GetCacheStats returns a snapshot of the noise DH cache counters.
// Safe to call concurrently with DH.
func GetCacheStats() CacheStats {
	dhCacheMu.RLock()
	size := len(dhCache)
	dhCacheMu.RUnlock()
	return CacheStats{
		Hits:      dhCacheHits.Load(),
		Misses:    dhCacheMisses.Load(),
		Evictions: dhCacheEvictions.Load(),
		Size:      size,
		Capacity:  dhCacheMax,
	}
}

// DHLen helps to implement `noise.DHFunc`.
func (Secp256k1) DHLen() int {
	return 33
}

// DHName helps to implement `noise.DHFunc`.
func (Secp256k1) DHName() string {
	return "Secp256k1"
}
