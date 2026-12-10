package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// GlobalDeferred is a global of var g = value whose value is not a literal.
// Pass one records it, and its type is the type of the value once the types
// of the functions and of the other globals are known, as in Go
// (https://go.dev/ref/spec#Variable_declarations).
type GlobalDeferred struct {
	// GlobalDeferredDeclarator is the name, which declares the global later.
	GlobalDeferredDeclarator CXArgumentIndex
	GlobalDeferredPackage    CXPackageIndex
	GlobalDeferredFile       SourceFileGid
	// The value starts at the start position and ends before the end position.
	GlobalDeferredStartLine   int
	GlobalDeferredStartColumn int
	GlobalDeferredEndLine     int
	GlobalDeferredEndColumn   int
	// A value of var a, b = f() has GlobalDeferredResults results, of which
	// the global takes the one at GlobalDeferredResult. Other values have 0.
	GlobalDeferredResult  int
	GlobalDeferredResults int
}

// GlobalInitializer is the run of SysInitExpressions that initializes one global,
// which the init function orders by dependency, as Go does
// (https://go.dev/ref/spec#Package_initialization).
type GlobalInitializer struct {
	GlobalInitializerPackage CXPackageIndex
	GlobalInitializerName    stringpool.StringGid
	GlobalInitializerStart   int
	GlobalInitializerEnd     int
	// GlobalInitializerOthers are the other globals the run initializes, as b
	// of var a, b = f().
	GlobalInitializerOthers []stringpool.StringGid
}

// CXProgramGlobalDeferredAdd records the global of declarator, whose value
// starts and ends at the positions given.
func (prgrm *CXProgram) CXProgramGlobalDeferredAdd(deferred GlobalDeferred) {
	prgrm.CxIrState.CxIrStateGlobalsDeferred = append(prgrm.CxIrState.CxIrStateGlobalsDeferred, deferred)
}

// CXProgramGlobalInitializerAdd records that SysInitExpressions from start on
// initializes the global name of the package pkg.
func (prgrm *CXProgram) CXProgramGlobalInitializerAdd(pkg CXPackageIndex, globalName stringpool.StringGid, start int, others ...stringpool.StringGid) {
	prgrm.CxIrState.CxIrStateGlobalInitializers = append(prgrm.CxIrState.CxIrStateGlobalInitializers, GlobalInitializer{
		GlobalInitializerPackage: pkg,
		GlobalInitializerName:    globalName,
		GlobalInitializerStart:   start,
		GlobalInitializerEnd:     len(prgrm.SysInitExpressions),
		GlobalInitializerOthers:  others,
	})
}

// GlobalConstantKey names a global that a const declares, by its package and
// name.
type GlobalConstantKey struct {
	GlobalConstantKeyPackage CXPackageIndex
	GlobalConstantKeyName    stringpool.StringGid
}

// CXProgramGlobalConstantAdd records that the global name of the package pkg
// is a const.
func (prgrm *CXProgram) CXProgramGlobalConstantAdd(pkg CXPackageIndex, globalName stringpool.StringGid) {
	if prgrm.CxIrState.CxIrStateGlobalConstants == nil {
		prgrm.CxIrState.CxIrStateGlobalConstants = map[GlobalConstantKey]bool{}
	}
	prgrm.CxIrState.CxIrStateGlobalConstants[GlobalConstantKey{GlobalConstantKeyPackage: pkg, GlobalConstantKeyName: globalName}] = true
}

// CXProgramGlobalConstant says whether the global name of the package pkg is
// a const.
func (prgrm *CXProgram) CXProgramGlobalConstant(pkg CXPackageIndex, globalName stringpool.StringGid) bool {
	return prgrm.CxIrState.CxIrStateGlobalConstants[GlobalConstantKey{GlobalConstantKeyPackage: pkg, GlobalConstantKeyName: globalName}]
}
