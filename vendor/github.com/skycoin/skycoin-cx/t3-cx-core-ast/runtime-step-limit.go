package ast

import (
	"strconv"
)

// RuntimeStepLimit is the value of a run that reached its step limit, the
// ProgramStepLimit the host set.
type RuntimeStepLimit struct {
	RuntimeStepLimitSteps uint64
}

func (stepLimit RuntimeStepLimit) Error() string {
	return "step limit of " + strconv.FormatUint(stepLimit.RuntimeStepLimitSteps, 10) + " steps reached"
}
