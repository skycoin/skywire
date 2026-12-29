package hostcommand

// CommandKindRow describes one kind. CommandKindRowClass is its class under
// the host provider. A provider whose result follows from the run, such as
// the memory ram disk, records the command as pure instead.
type CommandKindRow struct {
	CommandKindRowKind  CommandKind
	CommandKindRowName  CommandKindRecordName
	CommandKindRowGroup CommandGroupName
	CommandKindRowClass CommandClass
}

// CommandKindRowOf returns the row of kind, and false for a number that is
// not a kind.
func CommandKindRowOf(kind CommandKind) (CommandKindRow, bool) {
	low, high := 0, len(CommandKindTable)
	for low < high {
		middle := (low + high) / 2
		switch row := CommandKindTable[middle]; {
		case row.CommandKindRowKind == kind:
			return row, true
		case row.CommandKindRowKind < kind:
			low = middle + 1
		default:
			high = middle
		}
	}
	return CommandKindRow{}, false
}
