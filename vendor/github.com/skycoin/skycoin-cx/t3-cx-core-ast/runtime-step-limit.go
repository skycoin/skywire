package ast

import (
	"strconv"
)

// RuntimeStepLimit is the value of a run that reached its step limit, the
// step_limit of a chain spec, see docs/Chain.md.
type RuntimeStepLimit struct {
	RuntimeStepLimitSteps uint64
}

func (stepLimit RuntimeStepLimit) Error() string {
	return "step limit of " + strconv.FormatUint(stepLimit.RuntimeStepLimitSteps, 10) + " steps reached"
}
