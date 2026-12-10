package ast

//go:generate go run ../t0-cx-core-objmodelgen -dir .

import (
	"fmt"
	"os"

	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// CxIrState holds one manager of each IR object type and is the only owner of
// every IR object, see docs/ObjectModel.md. Until phase 5 of CXProgram a
// program reaches its state through CXProgram.CxIrState.
type CxIrState struct {
	StringPool stringpool.StringPool
	// SourceFileMng holds every source file path once, see #413.
	SourceFileMng SourceFileMng
	// CompileErrorList holds the compile errors found so far, see #413.
	CompileErrorList CompileErrorList
	// Names the compiler and the run start look up, interned by CxIrStateInit
	// so that they work on a frozen pool. Main names the main package and main.
	CxIrStateNameMain        stringpool.StringGid
	CxIrStateNameSysInit     stringpool.StringGid
	CxIrStateNameOsArgs      stringpool.StringGid
	CxIrStateNameOs          stringpool.StringGid
	CXProgramMng             CXProgramMng
	CXPackageMng             CXPackageMng
	CXFunctionMng            CXFunctionMng
	CXNativeFunctionMng      CXNativeFunctionMng
	CXStructMng              CXStructMng
	CXExpressionMng          CXExpressionMng
	CXAtomicOperatorMng      CXAtomicOperatorMng
	CXLineMng                CXLineMng
	CXArgumentMng            CXArgumentMng
	CXArgumentDebugMng       CXArgumentDebugMng
	CXTypeSignatureMng       CXTypeSignatureMng
	CXTypeSignatureArrayMng  CXTypeSignatureArrayMng
	CXTypeSignatureStructMng CXTypeSignatureStructMng
	CXCallMng                CXCallMng
	// CxIrStateGlobalsDeferred holds the globals whose type pass one cannot
	// read, until the inference pass types them.
	CxIrStateGlobalsDeferred []GlobalDeferred
	// CxIrStateGlobalInitializers holds the run of SysInitExpressions of each global.
	CxIrStateGlobalInitializers []GlobalInitializer
	// CxIrStateAffordanceLiterals holds the aff literals whose value is written
	// once every function body is compiled. It is not serialized.
	CxIrStateAffordanceLiterals []AffordanceLiteral
	// CxIrStateNativeNames caches the built-ins CXProgramNativeFind found by
	// name Gids. It is a compile cache and is not serialized.
	CxIrStateNativeNames map[NativeNameKey]NativeNameFound
	// CxIrStateGlobalConstants holds the globals a const declares, which no
	// statement assigns. It is a compile table and is not serialized.
	CxIrStateGlobalConstants map[GlobalConstantKey]bool
	// CxIrStateCompileTarget holds the facts a compile-time #if reads. It is
	// compile state and is not serialized.
	CxIrStateCompileTarget CompileTarget
}

// CxIrStateMngLen is the type tag of one manager's objects and its LiveCount,
// for the teardown test. objmodel.GidTypeTagNameTable names the tag.
type CxIrStateMngLen struct {
	TypeTag   objmodel.TypeTag
	LiveCount int
}

// CxIrStateInit sets up every manager. One state holds one program, and the
// call stack has its fixed size. The other Caps are at least twice the most
// objects one compile stage allocates for any program in tests/ and
// examples/, so a stage never fills a manager. A manager no stage uses yet
// starts at 64.
func (state *CxIrState) CxIrStateInit() {
	state.StringPool.StringPoolInit(1024, 16384)
	state.SourceFileMng.SourceFileMngInit(16)
	state.CompileErrorList.CompileErrorListInit(16)
	state.CxIrStateNameMain = state.StringPool.StringPoolIntern([]byte(opcodetable.MainPackage))
	state.CxIrStateNameSysInit = state.StringPool.StringPoolIntern([]byte(opcodetable.SysInitFunction))
	state.CxIrStateNameOsArgs = state.StringPool.StringPoolIntern([]byte(opcodetable.OsArgs))
	state.CxIrStateNameOs = state.StringPool.StringPoolIntern([]byte(opcodetable.OsPackage))
	state.CXProgramMng.CXProgramMngInit(1, false)
	state.CXPackageMng.CXPackageMngInit(64, true)
	state.CXFunctionMng.CXFunctionMngInit(2048, true)
	state.CXNativeFunctionMng.CXNativeFunctionMngInit(64, true)
	state.CXStructMng.CXStructMngInit(64, true)
	state.CXExpressionMng.CXExpressionMngInit(64, true)
	state.CXAtomicOperatorMng.CXAtomicOperatorMngInit(64, true)
	state.CXLineMng.CXLineMngInit(2048, true)
	state.CXArgumentMng.CXArgumentMngInit(8192, true)
	state.CXArgumentDebugMng.CXArgumentDebugMngInit(4096, true)
	state.CXTypeSignatureMng.CXTypeSignatureMngInit(8192, true)
	state.CXTypeSignatureArrayMng.CXTypeSignatureArrayMngInit(1024, true)
	state.CXTypeSignatureStructMng.CXTypeSignatureStructMngInit(256, true)
	state.CXCallMng.CXCallMngInit(int(opcodetable.CallStackFrameCount), false)
}

// CxIrStateTeardown1 releases the program. Releasing every object the
// program owns through the owner relations is #300, once they are Gids.
func (state *CxIrState) CxIrStateTeardown1() {
	programMng := &state.CXProgramMng
	for index, live := range programMng.CXProgramMngLive {
		if live {
			generation := programMng.CXProgramMngGenerations[index]
			programMng.CXProgramRelease(CXProgramGid(objmodel.GidCompose(CXProgramGidTypeTag, generation, uint32(index))))
		}
	}
}

// CxIrStateTeardown2 tears every manager down, which asserts that its Len is 0.
func (state *CxIrState) CxIrStateTeardown2() {
	state.CXProgramMng.CXProgramMngTeardown()
	state.CXPackageMng.CXPackageMngTeardown()
	state.CXFunctionMng.CXFunctionMngTeardown()
	state.CXNativeFunctionMng.CXNativeFunctionMngTeardown()
	state.CXStructMng.CXStructMngTeardown()
	state.CXExpressionMng.CXExpressionMngTeardown()
	state.CXAtomicOperatorMng.CXAtomicOperatorMngTeardown()
	state.CXLineMng.CXLineMngTeardown()
	state.CXArgumentMng.CXArgumentMngTeardown()
	state.CXArgumentDebugMng.CXArgumentDebugMngTeardown()
	state.CXTypeSignatureMng.CXTypeSignatureMngTeardown()
	state.CXTypeSignatureArrayMng.CXTypeSignatureArrayMngTeardown()
	state.CXTypeSignatureStructMng.CXTypeSignatureStructMngTeardown()
	state.CXCallMng.CXCallMngTeardown()
}

// CxIrStateMngGrowBoundary grows every growable manager whose free slots
// are under half of its Cap to the next power of two, and prints a warning
// for each. It moves the arrays, so it runs only where no Get pointer is
// held, between compile stages and main loop iterations, see
// docs/ObjectModel.md.
func (state *CxIrState) CxIrStateMngGrowBoundary() {
	cxIrStateGrowWarn("CXProgramMng", state.CXProgramMng.CXProgramMngGrowBoundary)
	cxIrStateGrowWarn("CXPackageMng", state.CXPackageMng.CXPackageMngGrowBoundary)
	cxIrStateGrowWarn("CXFunctionMng", state.CXFunctionMng.CXFunctionMngGrowBoundary)
	cxIrStateGrowWarn("CXNativeFunctionMng", state.CXNativeFunctionMng.CXNativeFunctionMngGrowBoundary)
	cxIrStateGrowWarn("CXStructMng", state.CXStructMng.CXStructMngGrowBoundary)
	cxIrStateGrowWarn("CXExpressionMng", state.CXExpressionMng.CXExpressionMngGrowBoundary)
	cxIrStateGrowWarn("CXAtomicOperatorMng", state.CXAtomicOperatorMng.CXAtomicOperatorMngGrowBoundary)
	cxIrStateGrowWarn("CXLineMng", state.CXLineMng.CXLineMngGrowBoundary)
	cxIrStateGrowWarn("CXArgumentMng", state.CXArgumentMng.CXArgumentMngGrowBoundary)
	cxIrStateGrowWarn("CXArgumentDebugMng", state.CXArgumentDebugMng.CXArgumentDebugMngGrowBoundary)
	cxIrStateGrowWarn("CXTypeSignatureMng", state.CXTypeSignatureMng.CXTypeSignatureMngGrowBoundary)
	cxIrStateGrowWarn("CXTypeSignatureArrayMng", state.CXTypeSignatureArrayMng.CXTypeSignatureArrayMngGrowBoundary)
	cxIrStateGrowWarn("CXTypeSignatureStructMng", state.CXTypeSignatureStructMng.CXTypeSignatureStructMngGrowBoundary)
	cxIrStateGrowWarn("CXCallMng", state.CXCallMng.CXCallMngGrowBoundary)
}

// cxIrStateMngName is the name of a manager field of CxIrState, as a
// warning names it.
type cxIrStateMngName string

func cxIrStateGrowWarn(mngName cxIrStateMngName, grow func() (int, int)) {
	if oldCap, newCap := grow(); newCap != oldCap {
		fmt.Fprintf(os.Stderr, "warning: object model %s grew from Cap %d to %d\n", mngName, oldCap, newCap)
	}
}

// CxIrStateMngLens returns the type tag and LiveCount of each manager.
func (state *CxIrState) CxIrStateMngLens() []CxIrStateMngLen {
	return []CxIrStateMngLen{
		{CXProgramGidTypeTag, state.CXProgramMng.CXProgramLen()},
		{CXPackageGidTypeTag, state.CXPackageMng.CXPackageLen()},
		{CXFunctionGidTypeTag, state.CXFunctionMng.CXFunctionLen()},
		{CXNativeFunctionGidTypeTag, state.CXNativeFunctionMng.CXNativeFunctionLen()},
		{CXStructGidTypeTag, state.CXStructMng.CXStructLen()},
		{CXExpressionGidTypeTag, state.CXExpressionMng.CXExpressionLen()},
		{CXAtomicOperatorGidTypeTag, state.CXAtomicOperatorMng.CXAtomicOperatorLen()},
		{CXLineGidTypeTag, state.CXLineMng.CXLineLen()},
		{CXArgumentGidTypeTag, state.CXArgumentMng.CXArgumentLen()},
		{CXArgumentDebugGidTypeTag, state.CXArgumentDebugMng.CXArgumentDebugLen()},
		{CXTypeSignatureGidTypeTag, state.CXTypeSignatureMng.CXTypeSignatureLen()},
		{CXTypeSignatureArrayGidTypeTag, state.CXTypeSignatureArrayMng.CXTypeSignatureArrayLen()},
		{CXTypeSignatureStructGidTypeTag, state.CXTypeSignatureStructMng.CXTypeSignatureStructLen()},
		{CXCallGidTypeTag, state.CXCallMng.CXCallLen()},
	}
}
