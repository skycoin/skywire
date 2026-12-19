package cipherstate

// CipherState marks the taken handles of the incremental hash table.
type CipherState struct {
	CipherHashStateTaken [HashStateCountMax]bool
}
