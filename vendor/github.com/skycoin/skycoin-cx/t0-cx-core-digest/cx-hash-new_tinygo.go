//go:build tinygo

package digest

import "hash"

// CxHashNew returns a new incremental hash, the portable BLAKE3 of
// cx-hash-portable.go, as TinyGo cannot link the assembly of
// lukechampine.com/blake3.
func CxHashNew() hash.Hash {
	return cxHashPortableNew()
}

// CxHashOfBytes returns the digest of input. It allocates nothing.
func CxHashOfBytes(input []byte) [CxHashSizeBytes]byte {
	return cxHashPortableOfBytes(input)
}
