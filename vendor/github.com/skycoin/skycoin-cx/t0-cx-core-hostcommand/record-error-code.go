package hostcommand

// RecordErrorCode says why a command or a command result did not decode,
// see docs/ErrorHandling.md. 0 is no failure. Codes are never reused.
type RecordErrorCode uint32

const (
	RecordErrorCodeNone RecordErrorCode = 0
	// RecordErrorCodeTruncated: the input ends before the value does.
	RecordErrorCodeTruncated RecordErrorCode = 9001
	// RecordErrorCodeNotCanonical: a varint is longer than its value needs.
	RecordErrorCodeNotCanonical RecordErrorCode = 9002
	// RecordErrorCodeIntegerCount: the integer count is above 4 or ends in a zero integer.
	RecordErrorCodeIntegerCount RecordErrorCode = 9003
	// RecordErrorCodeKindUnknown: the command kind is not in CommandKindTable.
	RecordErrorCodeKindUnknown RecordErrorCode = 9004
	// RecordErrorCodeResultCode: the result code is outside int32.
	RecordErrorCodeResultCode RecordErrorCode = 9014
)
