package hostcommand

// RecordErrorCode says why a command or a command result did not decode,
// see docs/ErrorHandling.md. 0 is no failure. Codes are never reused.
type RecordErrorCode uint32

const (
	RecordErrorCodeNone         RecordErrorCode = 0
	RecordErrorCodeTruncated    RecordErrorCode = 9001
	RecordErrorCodeNotCanonical RecordErrorCode = 9002
	RecordErrorCodeIntegerCount RecordErrorCode = 9003
	RecordErrorCodeKindUnknown  RecordErrorCode = 9004
	RecordErrorCodeResultCode   RecordErrorCode = 9014
)

// RecordErrorDescriptionText says what a RecordErrorCode means.
type RecordErrorDescriptionText string

var recordErrorCodeText = map[RecordErrorCode]RecordErrorDescriptionText{
	RecordErrorCodeTruncated:    "ends before the value does",
	RecordErrorCodeNotCanonical: "a varint is longer than its value needs",
	RecordErrorCodeIntegerCount: "the integer count is above 4 or ends in a zero integer",
	RecordErrorCodeKindUnknown:  "the command kind is not in CommandKindTable",
	RecordErrorCodeResultCode:   "the result code is outside int32",
}

// RecordErrorCodeText returns what code means.
func RecordErrorCodeText(code RecordErrorCode) RecordErrorDescriptionText {
	if text, found := recordErrorCodeText[code]; found {
		return text
	}
	return "no failure"
}
