//go:build !cxfx

package graphics

import opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"

// ConstantsInit registers nothing in a cx built without cxfx.
func ConstantsInit(constantAdd func(code int, constantName opcodetable.CXBuiltinName, constantI32 int32)) {
}
