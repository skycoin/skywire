package ir

// Slot is the byte layout of one function input or output in its frame.
type Slot struct {
	SlotOffset    uint32
	SlotSizeBytes uint32
}
