package hostrecord

import (
	"fmt"

	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
)

// RecordError is a failure to decode, write or verify a record. Records
// come from files and peers, so failures are returned, see
// docs/ErrorHandling.md.
type RecordError struct {
	RecordErrorCode    hostcommand.RecordErrorCode
	RecordErrorOffset  int
	RecordErrorMessage string
}

// recordErrorNew returns a RecordError at offset with the text of code and
// a formatted detail.
func recordErrorNew(code hostcommand.RecordErrorCode, offset int, format string, arguments ...interface{}) *RecordError {
	message := hostcommand.RecordErrorCodeText(code)
	if format != "" {
		message += ": " + fmt.Sprintf(format, arguments...)
	}
	return &RecordError{RecordErrorCode: code, RecordErrorOffset: offset, RecordErrorMessage: fmt.Sprintf("byte %d: %s", offset, message)}
}
