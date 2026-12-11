package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// AffordanceClauseArgument is the name in the parentheses of one clause and
// where the clause starts. A clause the literal leaves out has StringGidNil.
type AffordanceClauseArgument struct {
	AffordanceClauseArgumentName   stringpool.StringGid
	AffordanceClauseArgumentLine   int
	AffordanceClauseArgumentColumn int
}
