package ast

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// NativeNameEntry is one registered built-in name and its code.
type NativeNameEntry struct {
	NativeNameEntryText opcodetable.CXBuiltinName
	NativeNameEntryCode int
}
