package cipherstate

// HashState is one incremental hash of the cipher library. The library keeps
// the hash itself by the Gid of this object, so the vm links no hash.
type HashState struct{}
