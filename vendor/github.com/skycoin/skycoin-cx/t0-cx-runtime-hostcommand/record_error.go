package hostcommand

// RecordErrorCode says why a command or a record did not decode or verify,
// 9001 to 9499, see docs/ErrorHandling.md. 0 is no failure.
type RecordErrorCode uint32

const (
	RecordErrorCodeNone          RecordErrorCode = 0
	RecordErrorCodeTruncated     RecordErrorCode = 9001
	RecordErrorCodeNotCanonical  RecordErrorCode = 9002
	RecordErrorCodeIntegerCount  RecordErrorCode = 9003
	RecordErrorCodeKindUnknown   RecordErrorCode = 9004
	RecordErrorCodeMagic         RecordErrorCode = 9005
	RecordErrorCodeVersion       RecordErrorCode = 9006
	RecordErrorCodeClass         RecordErrorCode = 9007
	RecordErrorCodeSequence      RecordErrorCode = 9008
	RecordErrorCodeChainHash     RecordErrorCode = 9009
	RecordErrorCodeEnd           RecordErrorCode = 9010
	RecordErrorCodeSignature     RecordErrorCode = 9011
	RecordErrorCodeOutput        RecordErrorCode = 9012
	RecordErrorCodeMarker        RecordErrorCode = 9013
	RecordErrorCodeResultCode    RecordErrorCode = 9014
	RecordErrorCodeWriterEnded   RecordErrorCode = 9015
	RecordErrorCodeTrailingBytes RecordErrorCode = 9016
)

// RecordErrorDescriptionText says what a RecordErrorCode means.
type RecordErrorDescriptionText string

var recordErrorCodeText = map[RecordErrorCode]RecordErrorDescriptionText{
	RecordErrorCodeTruncated:     "ends before the value does",
	RecordErrorCodeNotCanonical:  "a varint is longer than its value needs",
	RecordErrorCodeIntegerCount:  "the integer count is above 4 or ends in a zero integer",
	RecordErrorCodeKindUnknown:   "the command kind is not in CommandKindTable",
	RecordErrorCodeMagic:         "not a CX host command record",
	RecordErrorCodeVersion:       "a record format this cx does not read",
	RecordErrorCodeClass:         "the command class is not one of the four",
	RecordErrorCodeSequence:      "the entry sequence is out of order",
	RecordErrorCodeChainHash:     "the hash chain is broken",
	RecordErrorCodeEnd:           "the end of the record does not match its entries",
	RecordErrorCodeSignature:     "the head signature does not verify",
	RecordErrorCodeOutput:        "the record output failed",
	RecordErrorCodeMarker:        "an unknown part marker",
	RecordErrorCodeResultCode:    "the result code is outside int32",
	RecordErrorCodeWriterEnded:   "the record writer has ended",
	RecordErrorCodeTrailingBytes: "bytes follow the end of the record",
}

// RecordErrorCodeText returns what code means.
func RecordErrorCodeText(code RecordErrorCode) RecordErrorDescriptionText {
	if text, found := recordErrorCodeText[code]; found {
		return text
	}
	return "no failure"
}
