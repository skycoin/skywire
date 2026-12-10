//go:build !nocxos

package fileopcodes

import opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"

// osConstant is one os.* constant, its CX name and its value.
type osConstant struct {
	osConstantName opcodetable.CXBuiltinName
	osConstantI32  int32
}

// constantCodeOsFirst is the constant code of os.ModeAppend, and each
// constant of osConstants after it takes the next code. The six codes before
// it were the os.RUN_* constants, which are the osproc.RUN_* constants of
// osproc-constants.go since 2611290003 (decision D170).
const constantCodeOsFirst = 0xFFFF + 6

// osConstants are the os.* constants in the order of their codes. os.ModeDir
// and os.ModeType are missing, as their values exceed math.MaxInt32 (FIXME:
// the file modes are uint32 in Go).
var osConstants = [...]osConstant{
	{"os.ModeAppend", 1073741824},
	{"os.ModeExclusive", 536870912},
	{"os.ModeTemporary", 268435456},
	{"os.ModeSymlink", 134217728},
	{"os.ModeDevice", 67108864},
	{"os.ModeNamedPipe", 33554432},
	{"os.ModeSocket", 16777216},
	{"os.ModeSetuid", 8388608},
	{"os.ModeSetgid", 4194304},
	{"os.ModeCharDevice", 2097152},
	{"os.ModeSticky", 1048576},
	{"os.ModeIrregular", 524288},
	{"os.ModePerm", 511},
	{"os.SEEK_SET", OsSeekSet},
	{"os.SEEK_CUR", OsSeekCurrent},
	{"os.SEEK_END", OsSeekEnd},
}

// ConstantsInit registers the os.* constants through constantAdd,
// actions.ConstI32Add in cx. Taking it as an argument keeps the compiler out
// of this package, so the cx build core can link the file library. It also
// registers the osproc.RUN_* constants.
func ConstantsInit(constantAdd func(code int, constantName opcodetable.CXBuiltinName, constantI32 int32)) {
	for index, constant := range osConstants {
		constantAdd(constantCodeOsFirst+index, constant.osConstantName, constant.osConstantI32)
	}
	OsprocConstantsInit(constantAdd)
}
