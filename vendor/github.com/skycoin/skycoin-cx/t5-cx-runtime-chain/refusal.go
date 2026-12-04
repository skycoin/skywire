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
	RefusalCode            RefusalCode
	RefusalDescriptionText RefusalDescriptionText
}

// RefusalDescriptionText says what a chain refused and why, the text cx
// chain prints for a Refusal.
type RefusalDescriptionText string

// refusalNew returns a Refusal with code and a formatted description.
func refusalNew(code RefusalCode, format string, arguments ...interface{}) *Refusal {
	return &Refusal{RefusalCode: code, RefusalDescriptionText: RefusalDescriptionText(fmt.Sprintf(format, arguments...))}
}
