package hostabilive

import (
	"math/rand/v2"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// randomI64Generate gives 64 random bits, from the seeded source of the program
// when it has one, as the rand opcodes do.
func (host *LiveHost) randomI64Generate(command hostabi.Command) {
	randomBitsNext := host.liveHostRandomBitsNext
	if randomBitsNext == nil {
		randomBitsNext = rand.Uint64
	}
	command.CommandFieldSet(hostabi.RandomI64GenerateNumberOffset, int64(randomBitsNext()))
}
