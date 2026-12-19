package networkbatch

// NetReplayFormatVersion is the version of the replay record format.
const NetReplayFormatVersion = 1

// netRingCopy copies len(destination) bytes of ring from start, wrapping.
func netRingCopy(destination []byte, ring []byte, start int) {
	copied := copy(destination, ring[start:])
	copy(destination[copied:], ring)
}

// netPayloadQuote appends payload as a Go quoted string, printable ASCII as
// it is and every other byte as \xNN, without a Go string conversion.
func netPayloadQuote(line []byte, payload []byte) []byte {
	line = append(line, '"')
	for _, b := range payload {
		switch {
		case b == '"' || b == '\\':
			line = append(line, '\\', b)
		case b >= 0x20 && b < 0x7f:
			line = append(line, b)
		default:
			line = append(line, '\\', 'x', netHexDigits[b>>4], netHexDigits[b&15])
		}
	}
	return append(line, '"')
}

// NetReplayUpdatesLeft reports how many updates of the replay record are not
// shown yet.
func NetReplayUpdatesLeft() int {
	return len(netState.netReplay.replayUpdates) - netState.netReplay.replayNext
}

var netHexDigits = [16]byte{'0', '1', '2', '3', '4', '5', '6', '7', '8', '9', 'a', 'b', 'c', 'd', 'e', 'f'}
