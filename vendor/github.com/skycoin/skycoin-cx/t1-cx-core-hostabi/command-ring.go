package hostabi

import "encoding/binary"

// RingSizeBytes is the size of the ring of a program. A command with its bytes
// must fit in it.
const RingSizeBytes = 16 << 10

// Ring holds the command structs of a program at multiples of 8. The positions
// only grow, and a position modulo the size is an offset.
type Ring struct {
	ringMemory    []byte
	ringWritten   uint64
	ringExecuted  uint64
	ringReclaimed uint64
}

// RingMake returns an empty ring of sizeBytes, a multiple of 8.
func RingMake(sizeBytes int) Ring {
	return Ring{ringMemory: make([]byte, sizeBytes)}
}

// RingTake clears room for a command of lengthBytes, writes its header and
// returns it. False means that the ring has no room.
func (ring *Ring) RingTake(commandType CommandType, lengthBytes int) (Command, bool) {
	sizeBytes := uint64(len(ring.ringMemory))
	needed := uint64(lengthBytes+commandAlignmentMinusOne) &^ commandAlignmentMinusOne
	offset := ring.ringWritten % sizeBytes
	filler := uint64(0)
	if offset+needed > sizeBytes {
		filler = sizeBytes - offset
	}
	if filler > 0 && ring.ringReclaimed == ring.ringWritten {
		// An empty ring starts again at offset 0, so its full size is free.
		ring.ringWritten += filler
		ring.ringExecuted, ring.ringReclaimed = ring.ringWritten, ring.ringWritten
		offset, filler = 0, 0
	}
	if needed > sizeBytes || ring.ringWritten-ring.ringReclaimed+filler+needed > sizeBytes {
		return nil, false
	}
	if filler > 0 {
		// A command never crosses the end. A filler has type 0.
		ring.ringHeaderWrite(offset, 0, filler)
		ring.ringWritten += filler
		offset = 0
	}
	command := Command(ring.ringMemory[offset : offset+needed : offset+needed])
	clear(command)
	ring.ringHeaderWrite(offset, commandType, needed)
	ring.ringWritten += needed
	return command, true
}

func (ring *Ring) ringHeaderWrite(offset uint64, commandType CommandType, lengthBytes uint64) {
	binary.LittleEndian.PutUint32(ring.ringMemory[offset+CommandLengthOffset:], uint32(lengthBytes))
	binary.LittleEndian.PutUint16(ring.ringMemory[offset+CommandTypeOffset:], uint16(commandType))
	binary.LittleEndian.PutUint16(ring.ringMemory[offset+CommandFlagsOffset:], 0)
}

// RingNext returns the oldest command that has not run and marks it as run,
// false when there is none.
func (ring *Ring) RingNext() (Command, bool) {
	for ring.ringExecuted < ring.ringWritten {
		offset := ring.ringExecuted % uint64(len(ring.ringMemory))
		lengthBytes := uint64(binary.LittleEndian.Uint32(ring.ringMemory[offset+CommandLengthOffset:]))
		ring.ringExecuted += lengthBytes
		command := Command(ring.ringMemory[offset : offset+lengthBytes : offset+lengthBytes])
		if binary.LittleEndian.Uint16(command[CommandTypeOffset:]) != 0 {
			return command, true
		}
	}
	return nil, false
}

// RingReclaim frees every command that has run, once the program has read the
// outputs.
func (ring *Ring) RingReclaim() {
	ring.ringReclaimed = ring.ringExecuted
}
