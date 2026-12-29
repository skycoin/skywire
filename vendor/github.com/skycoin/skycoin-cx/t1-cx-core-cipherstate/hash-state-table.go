// Package cipherstate holds which incremental hash states of the cipher
// library are taken, the handles that the old loop and the vm both give
// out, see docs/CipherLibrary.md. It uses only the standard library, so the
// vm reaches it in every build and every core. The hashes themselves are
// in t4-cx-library-cipher, by the same handle.
package cipherstate

import "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"

// HashStateNew takes a free state and returns its index, the handle of a CX
// program, or false when every state is taken.
func (hashStates *HashStateMng) HashStateNew() (int32, bool) {
	gid := hashStates.HashStateAlloc()
	if gid == HashStateGidNil {
		return -1, false
	}
	return int32(gidtag.GidSlotIndex(int64(gid))), true
}

// HashStateIndexRelease frees the state hashStateIndex names, and reports
// false when it names no taken state.
func (hashStates *HashStateMng) HashStateIndexRelease(hashStateIndex int32) bool {
	return hashStates.HashStateRelease(hashStates.HashStateGidOfIndex(hashStateIndex))
}
