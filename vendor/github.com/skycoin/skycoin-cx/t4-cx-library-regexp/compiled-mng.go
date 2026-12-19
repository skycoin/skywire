//go:build !noregexp

package regexp

import (
	"regexp"

	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// CompiledMng holds the compiled expressions in a backing array, by the slot
// of the Gid of their expression plus one, and the empty expression at 0. A
// slot is nil for an expression that did not compile.
type CompiledMng struct {
	CompiledMngSlots []*regexp.Regexp
}

// CompiledGet returns the compiled form of expression, nil when it has none.
func (regexps *CompiledMng) CompiledGet(expression stringpool.StringGid) *regexp.Regexp {
	if index := compiledMngIndex(expression); index < len(regexps.CompiledMngSlots) {
		return regexps.CompiledMngSlots[index]
	}
	return nil
}

// CompiledSet records compiled as the compiled form of expression.
func (regexps *CompiledMng) CompiledSet(expression stringpool.StringGid, compiled *regexp.Regexp) {
	index := compiledMngIndex(expression)
	for len(regexps.CompiledMngSlots) <= index {
		regexps.CompiledMngSlots = append(regexps.CompiledMngSlots, nil)
	}
	regexps.CompiledMngSlots[index] = compiled
}
