package ast

//go:generate go run ../t0-cx-tools-objmodelgen -dir .

import (
	"fmt"
	"io"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// CxIrState holds one manager of each IR object type and is the only owner of
// every IR object, see docs/ObjectModel.md. Until phase 5 of CXProgram a
// program reaches its state through CXProgram.CxIrState.
type CxIrState struct {
	// CxIrStateRunInvariant is what the checks of the run of this program
	// belong to, see docs/RunState.md.
	CxIrStateRunInvariant assert.RunInvariantState
	StringPool            stringpool.StringPool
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
	// CxIrStateCompileHost is what the caller gives the compiler of the computer.
	// It is compile state and is not serialized.
	CxIrStateCompileHost CompileHost
}

// CxIrStateInit sets up every manager. One state holds one program, and the
// call stack has its fixed size. The other Caps are at least twice the most
// objects one compile stage allocates for any program in tests/ and
// examples/, so a stage never fills a manager. A manager no stage uses yet
// starts at 64.
func (state *CxIrState) CxIrStateInit() {
	run := &state.CxIrStateRunInvariant
	state.StringPool.StringPoolInit(1024, 16384)
	state.StringPool.StringPoolRunInvariant = run
	state.SourceFileMng.SourceFileMngInit(run, 16)
	state.CompileErrorList.CompileErrorListInit(16)
	state.CxIrStateNameMain = state.StringPool.StringPoolIntern([]byte(opcodetable.MainPackage))
	state.CxIrStateNameSysInit = state.StringPool.StringPoolIntern([]byte(opcodetable.SysInitFunction))
	state.CxIrStateNameOsArgs = state.StringPool.StringPoolIntern([]byte(opcodetable.OsArgs))
	state.CxIrStateNameOs = state.StringPool.StringPoolIntern([]byte(opcodetable.OsPackage))
	state.CXProgramMng.CXProgramMngInit(run, 1, false)
	state.CXPackageMng.CXPackageMngInit(run, 64, true)
	state.CXFunctionMng.CXFunctionMngInit(run, 2048, true)
	state.CXNativeFunctionMng.CXNativeFunctionMngInit(run, 64, true)
	state.CXStructMng.CXStructMngInit(run, 64, true)
	state.CXExpressionMng.CXExpressionMngInit(run, 64, true)
	state.CXAtomicOperatorMng.CXAtomicOperatorMngInit(run, 64, true)
	state.CXLineMng.CXLineMngInit(run, 2048, true)
	state.CXArgumentMng.CXArgumentMngInit(run, 8192, true)
	state.CXArgumentDebugMng.CXArgumentDebugMngInit(run, 4096, true)
	state.CXTypeSignatureMng.CXTypeSignatureMngInit(run, 8192, true)
	state.CXTypeSignatureArrayMng.CXTypeSignatureArrayMngInit(run, 1024, true)
	state.CXTypeSignatureStructMng.CXTypeSignatureStructMngInit(run, 256, true)
	state.CXCallMng.CXCallMngInit(run, int(opcodetable.CallStackFrameCount), false)
}

// CxIrStateTeardown1 releases the program. Releasing every object the
// program owns through the owner relations is #300, once they are Gids.
func (state *CxIrState) CxIrStateTeardown1() {
	programMng := &state.CXProgramMng
	for index, live := range programMng.CXProgramMngLive {
		if live {
			generation := programMng.CXProgramMngGenerations[index]
			programMng.CXProgramRelease(CXProgramGid(objmodel.GidCompose(&state.CxIrStateRunInvariant, CXProgramGidTypeTag, generation, uint32(index))))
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
func (state *CxIrState) CxIrStateMngGrowBoundary(stderr io.Writer) {
	cxIrStateGrowWarn(stderr, "CXProgramMng", state.CXProgramMng.CXProgramMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXPackageMng", state.CXPackageMng.CXPackageMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXFunctionMng", state.CXFunctionMng.CXFunctionMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXNativeFunctionMng", state.CXNativeFunctionMng.CXNativeFunctionMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXStructMng", state.CXStructMng.CXStructMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXExpressionMng", state.CXExpressionMng.CXExpressionMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXAtomicOperatorMng", state.CXAtomicOperatorMng.CXAtomicOperatorMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXLineMng", state.CXLineMng.CXLineMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXArgumentMng", state.CXArgumentMng.CXArgumentMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXArgumentDebugMng", state.CXArgumentDebugMng.CXArgumentDebugMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXTypeSignatureMng", state.CXTypeSignatureMng.CXTypeSignatureMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXTypeSignatureArrayMng", state.CXTypeSignatureArrayMng.CXTypeSignatureArrayMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXTypeSignatureStructMng", state.CXTypeSignatureStructMng.CXTypeSignatureStructMngGrowBoundary)
	cxIrStateGrowWarn(stderr, "CXCallMng", state.CXCallMng.CXCallMngGrowBoundary)
}

func cxIrStateGrowWarn(stderr io.Writer, mngName cxIrStateMngName, grow func() (int, int)) {
	if oldCap, newCap := grow(); newCap != oldCap {
		fmt.Fprintf(stderr, "warning: object model %s grew from Cap %d to %d\n", mngName, oldCap, newCap) //nolint:errcheck // the warning is advice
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
