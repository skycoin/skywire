//go:build !noregexp

package regexp

import (
	"fmt"
	"io"
	"regexp"
	"unsafe"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes" // thin: only StrBytesRead, STR, CXRuntimeError; no depth gain
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// LibraryStateOf returns the regexp state of the run of prgrm, made at first use.
func LibraryStateOf(prgrm *ast.CXProgram) *LibraryState {
	state, found := prgrm.CxRunState.CxRunStatePackages[runstate.PackageCodeRegexp].(*LibraryState)
	if !found {
		state = &LibraryState{}
		prgrm.CxRunState.CxRunStatePackages[runstate.PackageCodeRegexp] = state
	}
	return state
}

func compiledMngIndex(expression stringpool.StringGid) int {
	if expression == stringpool.StringGidNil {
		return 0
	}
	return int(objmodel.GidIndex(int64(expression))) + 1
}

// expOffset returns the offset of the `exp` field of the CX `regexp.Regexp`
// held by value. The field holds the expression, which finds its compiled
// form. exp is the only field PackageRegister gives Regexp, so it starts the
// struct.
func expOffset(cxValue ast.CXValue) valuetypes.Pointer {
	return cxValue.Offset
}

// regexpCompile is a helper function for `OpRegexpMustCompile` and
// `OpRegexpCompile`. It writes the CX structure `regexp.Regexp` and compiles
// its expression once, interned in LibraryPool.
// GCREACH: allocates the expression str, which adds to the GC pressure,
// see docs/GarbageCollector.md.
// VIOLATION STRHOT-142: B, regexp.Compile takes the expression as a string, a view of pool bytes, #412.
// VIOLATION VMALLOC-017: compiles and matches with the Go regexp package, #407.
func regexpCompile(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) error {
	exp := inputs[0].StrBytesGet(prgrm)

	// The CX Regexp only holds the expression. The same expression in two
	// parts of a program shares one compiled instance.
	ast.StrBytesAllocateAt(prgrm, expOffset(outputs[0]), exp, nil)

	library := LibraryStateOf(prgrm)
	expression, room := library.LibraryPool.StringPoolInternBounded(exp)
	if !room {
		ast.RuntimeFaultRaise(prgrm, regexpPoolFull{})
		return nil
	}
	if library.LibraryCompiledMng.CompiledGet(expression) != nil {
		return nil
	}
	text := library.LibraryPool.StringPoolBytes(expression)
	r, err := regexp.Compile(unsafe.String(unsafe.SliceData(text), len(text)))
	if err != nil {
		return err
	}
	library.LibraryCompiledMng.CompiledSet(expression, r)
	return nil
}

// OpRegexpMustCompile is a wrapper for golang's `regexp`'s `MustCompile`.
func OpRegexpMustCompile(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	err := regexpCompile(prgrm, inputs, outputs)

	if err != nil {
		regexpMustCompileFailureReport(prgrm, err)
	}
}

// regexpMustCompileFailureReport writes the error of a failed MustCompile to
// standard error and raises CXRuntimeError.
// STRHOT REPORTER: builds the text of the Go regexp error, #412.
func regexpMustCompileFailureReport(prgrm *ast.CXProgram, err error) {
	regexpStderrWrite(prgrm, err.Error()+"\n")
	ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeError)
}

// regexpStderrWrite writes text to the standard error of prgrm. A failed
// write is dropped, as a failed print is.
func regexpStderrWrite(prgrm *ast.CXProgram, text string) {
	if _, err := io.WriteString(prgrm.ProgramStderrWriterOf(), text); err != nil {
		return
	}
}

// OpRegexpCompile is a wrapper for golang's `regexp`'s `Compile`. Its second
// output is the text of the error, empty on success.
// VIOLATION STRHOT-143: B, Go gives the regexp error only as text, copied into the str, #412.
func OpRegexpCompile(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	err := regexpCompile(prgrm, inputs, outputs)
	if prgrm.RuntimeFaultRaised() {
		return
	}

	var errText []byte
	if err != nil {
		failureText := err.Error()
		errText = unsafe.Slice(unsafe.StringData(failureText), len(failureText))
	}
	outputs[1].StrBytesSet(prgrm, errText)
}

// OpRegexpFind is a wrapper for golang's `regexp`'s `Find`.
// VIOLATION VMALLOC-017: compiles and matches with the Go regexp package, #407.
func OpRegexpFind(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	exp := valuetypes.StrBytesRead(prgrm.Memory, expOffset(inputs[0]))
	library := LibraryStateOf(prgrm)
	expression, found := library.LibraryPool.StringPoolFind(exp)
	r := library.LibraryCompiledMng.CompiledGet(expression)
	if !found || r == nil {
		regexpFindFailureReport(prgrm, exp)
		return
	}
	outputs[0].StrBytesSet(prgrm, r.Find(inputs[1].StrBytesGet(prgrm)))
}

// regexpFindFailureReport writes that Find ran on a Regexp whose expression
// exp did not compile and raises CXRuntimeError.
// STRHOT REPORTER: builds the text from the expression bytes, #412.
func regexpFindFailureReport(prgrm *ast.CXProgram, exp []byte) {
	regexpStderrWrite(prgrm, fmt.Sprintf("regexp: Find on a Regexp that did not compile: %s\n", exp))
	ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeError)
}
