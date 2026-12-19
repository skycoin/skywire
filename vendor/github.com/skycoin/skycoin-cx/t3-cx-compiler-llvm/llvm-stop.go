package llvm

// Stop is a run time check of the emitted code that ends the run.
type Stop uint8

const (
	StopDivideByZero Stop = iota
	StopStackOverflow
	StopIndexNegative
	StopAddressInvalid
	StopIndexOutOfRange
	StopCipherHashStateInvalid
	StopCipherHashStateTableFull
	StopNetReplayRecordMismatch
	StopCount
)
