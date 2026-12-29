package hostabirecord

import (
	"encoding/binary"
	"fmt"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// recordEntriesCheck walks the entries of a record once, so that a replay can
// read them without a check of their size. A record without its end is refused.
func recordEntriesCheck(entries []byte) error {
	for commandCount := uint64(0); ; commandCount++ {
		if len(entries) < recordEntryTypeSizeBytes {
			return replayError("the record is cut off")
		}
		commandType := hostabi.CommandType(binary.LittleEndian.Uint16(entries))
		if commandType == recordEntryEnd {
			if len(entries) != recordEntryTypeSizeBytes+recordFieldSizeBytes || binary.LittleEndian.Uint64(entries[recordEntryTypeSizeBytes:]) != commandCount {
				return replayError("the end of the record is damaged")
			}
			return nil
		}
		if hostabi.CommandDefinitionOf(commandType) == nil {
			return replayError(fmt.Sprintf("the record has a command of unknown type %#x", uint16(commandType)))
		}
		sizeBytes := recordEntryHeaderSizeBytes + hostabi.CommandSizeTable[commandType.CommandTypeIndex()] - commandInputsEnd(commandType)
		if len(entries) < sizeBytes {
			return replayError("the record is cut off")
		}
		if commandType == hostabi.CommandTypeFileBytesRead {
			byteCount := int64(binary.LittleEndian.Uint64(entries[recordEntryHeaderSizeBytes:]))
			if byteCount < 0 || byteCount > int64(len(entries)-sizeBytes) {
				return replayError("the record is cut off")
			}
			sizeBytes += int(byteCount)
		}
		entries = entries[sizeBytes:]
	}
}
