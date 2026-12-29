package hostabiopcodes

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// PackageRegister adds the package cx_host_abi to prgrm. Its functions are
// the opcodes of opcodetable.OpcodeGroupHostAbi, which HostAbiOpcodeDispatch
// runs on the old loop and the vm runs itself.
func PackageRegister(prgrm *ast.CXProgram) {
	prgrm.PackageAdd(ast.PackageMake(prgrm.CXProgramNameIntern(hostabi.PackageNameText)))
}
