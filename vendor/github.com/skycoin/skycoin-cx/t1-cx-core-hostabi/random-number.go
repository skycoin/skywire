package hostabi

import "math/bits"

// RandomNumberReduce makes a number in [0, limit) of 64 random bits, limit above
// 0. False asks for other bits. The reduction is Lemire's with rejection on 64
// bits, so every host and both loops make the same numbers of the same bits,
// which IntN of math/rand/v2 does not promise.
func RandomNumberReduce(randomBits uint64, limit uint64) (uint64, bool) {
	high, low := bits.Mul64(randomBits, limit)
	return high, low >= limit || low >= -limit%limit
}
