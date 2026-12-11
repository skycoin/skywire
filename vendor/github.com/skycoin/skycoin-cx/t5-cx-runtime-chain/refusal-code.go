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

// refusalNew returns a Refusal with code and a formatted description.
func refusalNew(code RefusalCode, format string, arguments ...interface{}) *Refusal {
	return &Refusal{RefusalCode: code, RefusalDescriptionText: RefusalDescriptionText(fmt.Sprintf(format, arguments...))}
}
