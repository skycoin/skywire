package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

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
