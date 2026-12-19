package ast

// AffordanceClause names a clause of an aff literal.
type AffordanceClause int32

const (
	AffordanceClauseMemory AffordanceClause = iota
	AffordanceClausePackage
	AffordanceClauseFunction
	AffordanceClauseVariable
	AffordanceClauseStruct
	AffordanceClauseCount
)
