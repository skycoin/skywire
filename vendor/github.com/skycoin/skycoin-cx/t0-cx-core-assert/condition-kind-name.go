package assert

// ConditionKindName names the kind of a failed check in the stderr report.
type ConditionKindName string

// The kinds of check, one for each exported function.
const (
	ConditionKindPrecondition  ConditionKindName = "precondition"
	ConditionKindInvariant     ConditionKindName = "invariant"
	ConditionKindPostcondition ConditionKindName = "postcondition"
	ConditionKindUnreachable   ConditionKindName = "unreachable"
)
