package gostd

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-interpreter"
)

// functionValueResults are the results of one call of a CX function value
// from Go, such as the mapping of strings.Map (skycoin-cx#895).
type functionValueResults struct {
	resultsProgram  *ast.CXProgram
	resultsFunction *ast.CXFunction
	resultsFrame    valuetypes.Pointer
	// resultsCalled is false when the call did not run or ended in a runtime
	// error, and every result then reads as zero.
	resultsCalled bool
}

// functionValueResultZero is read for each result of a call that did not run.
var functionValueResultZero [8]byte

// functionValueCall calls the CX function whose CXFunctionGid the function
// value gid holds with arguments, the bytes of each input. After a runtime
// error it runs nothing, so a Go function that keeps calling returns soon.
func functionValueCall(prgrm *ast.CXProgram, gid int64, arguments ...[]byte) functionValueResults {
	if prgrm.RuntimeFaultRaised() {
		return functionValueResults{}
	}
	function := ast.FunctionValueTarget(prgrm, ast.CXFunctionGid(gid))
	if function == nil {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeFunctionValueNil{})
		return functionValueResults{}
	}
	frame := interpreter.Callback(prgrm, ast.CXFunctionGid(gid), arguments)
	if prgrm.RuntimeFaultRaised() {
		return functionValueResults{}
	}
	return functionValueResults{resultsProgram: prgrm, resultsFunction: function, resultsFrame: frame, resultsCalled: true}
}

// functionValueResult returns the memory that starts at the result, the only
// one a bound callback has, which a valuetypes read
// takes at offset 0.
func (results functionValueResults) functionValueResult() []byte {
	if !results.resultsCalled {
		return functionValueResultZero[:]
	}
	prgrm := results.resultsProgram
	output := prgrm.CXTypeSignatureFromArrayGet(results.resultsFunction.OutputsGet(prgrm)[0])
	return prgrm.Memory[ast.FinalOffsetGet(prgrm, results.resultsFrame, nil, output):]
}

// functionValueArgument returns the bytes of the input value of a function
// value call, written by write, a valuetypes write of sizeBytes bytes.
func functionValueArgument[T any](write func([]byte, valuetypes.Pointer, T), sizeBytes int, argumentValue T) []byte {
	argument := make([]byte, sizeBytes)
	write(argument, 0, argumentValue)
	return argument
}
