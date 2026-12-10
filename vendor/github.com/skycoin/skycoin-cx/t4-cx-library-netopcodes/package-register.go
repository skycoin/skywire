package netopcodes

import (
	opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	networkbatch "github.com/skycoin/skycoin-cx/t1-cx-library-networkbatch"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// PackageRegister adds the net package to prgrm. The functions of sys/net
// are the opcodes of constants.OpcodeGroupNet, which NetOpcodeDispatch runs
// on the old loop and the vm runs itself, see docs/Networking.md.
func PackageRegister(prgrm *ast.CXProgram) {
	networkbatch.NetPrepare()

	// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
	// Now a constructor call, site S1427.
	netPkg := ast.PackageMake(prgrm.CXProgramNameIntern("net"))
	// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
	// Now an arena insert, site S1428.
	prgrm.PackageAdd(netPkg)
}

// The constant codes of the net.Trigger* and net.Error* constants.
const (
	constNetTriggerFirst = iota + 0x2FFFF
	constNetErrorFirst   = constNetTriggerFirst + int(networkbatch.NetTriggerCount)
)

// ConstantsInit registers the net.Trigger* and net.Error* constants through
// constantAdd, actions.ConstI32Add in cx, which keeps the compiler out of
// the cx build core.
func ConstantsInit(constantAdd func(code int, constantName opcodetable.CXBuiltinName, constantI32 int32)) {
	triggers := [networkbatch.NetTriggerCount]opcodetable.CXBuiltinName{"None", "Data", "Accepted", "Connected", "Listening", "Closed", "Error", "Timeout", "Dropped"}
	for triggerIndex, triggerName := range triggers {
		constantAdd(constNetTriggerFirst+triggerIndex, "net.Trigger"+triggerName, int32(triggerIndex))
	}
	errors := [networkbatch.NetErrorCount]opcodetable.CXBuiltinName{"None", "Other", "Refused", "Reset", "Timeout", "Address", "AddressInUse", "SocketTableFull"}
	for errorIndex, errorName := range errors {
		constantAdd(constNetErrorFirst+errorIndex, "net.Error"+errorName, int32(errorIndex))
	}
}
