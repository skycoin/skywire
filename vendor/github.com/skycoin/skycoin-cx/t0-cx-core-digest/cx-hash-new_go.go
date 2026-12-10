//go:build !tinygo

package digest

import (
	"hash"

	"lukechampine.com/blake3"
)

// CxHashNew returns a new incremental hash.
func CxHashNew() hash.Hash {
	return blake3.New(CxHashSizeBytes, nil)
}

// CxHashOfBytes returns the digest of input. It allocates nothing.
func CxHashOfBytes(input []byte) [CxHashSizeBytes]byte {
	return blake3.Sum256(input)
}
