// Package cipherstate holds which incremental hash states of the cipher
// library are taken, the handles that the old loop and the vm both give
// out, see docs/CipherLibrary.md. It uses only the standard library, so the
// vm reaches it in every build and every core. The hashes themselves are
// in t4-cx-library-cipher, by the same handle.
package cipherstate

// HashStateCountMax is the size of the incremental hash table. A program
// that holds more states at once ends with a runtime error.
const HashStateCountMax = 64

// VIOLATION: state outside State. Owner: t0-cx-library-cipherstate; moves to a per program state with the cxfx tables, see D45.
var cipherState CipherState

// HashStateTaken reports whether hashStateIndex names a taken state.
func HashStateTaken(hashStateIndex int32) bool {
	return uint32(hashStateIndex) < HashStateCountMax && cipherState.CipherHashStateTaken[hashStateIndex]
}

// HashStateNew takes a free state and returns its index, or false when
// every state is taken.
func HashStateNew() (int32, bool) {
	for hashStateIndex := range cipherState.CipherHashStateTaken {
		if !cipherState.CipherHashStateTaken[hashStateIndex] {
			cipherState.CipherHashStateTaken[hashStateIndex] = true
			return int32(hashStateIndex), true
		}
	}
	return -1, false
}

// HashStateRelease frees the state hashStateIndex names, and reports false
// when it names no taken state.
func HashStateRelease(hashStateIndex int32) bool {
	if !HashStateTaken(hashStateIndex) {
		return false
	}
	cipherState.CipherHashStateTaken[hashStateIndex] = false
	return true
}
