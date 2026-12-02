package chain

import "fmt"

// RefusalCode says which check of a chain failed.
type RefusalCode uint32

const (
	RefusalCodeSpec          RefusalCode = 2001
	RefusalCodeState         RefusalCode = 2002
	RefusalCodeCall          RefusalCode = 2003
	RefusalCodeRun           RefusalCode = 2004
	RefusalCodeOperation     RefusalCode = 2005
	RefusalCodeEntry         RefusalCode = 2006
	RefusalCodeStepLimit     RefusalCode = 2007
	RefusalCodeRecursion     RefusalCode = 2008
	RefusalCodeCallNotListed RefusalCode = 2009
)

// Refusal is a failure of a chain spec, state or call. A peer can send
// any of them, so they are returned, see docs/ErrorHandling.md.
type Refusal struct {
	RefusalCode    RefusalCode
	RefusalMessage string
}

// refusalNew returns a Refusal with code and a formatted message.
func refusalNew(code RefusalCode, format string, arguments ...interface{}) *Refusal {
	return &Refusal{RefusalCode: code, RefusalMessage: fmt.Sprintf(format, arguments...)}
}
