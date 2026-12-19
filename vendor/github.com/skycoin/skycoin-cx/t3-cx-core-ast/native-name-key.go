package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// NativeNameKey is the name a program looks a built-in up by, the Gids of its
// package, receiver and name. An empty part is left out of the name, so
// {os, nil, ReadFile} is "os.ReadFile" and {nil, nil, len} is "len".
type NativeNameKey struct {
	NativeNameKeyIndex    *NativeNameIndex
	NativeNameKeyPackage  stringpool.StringGid
	NativeNameKeyReceiver stringpool.StringGid
	NativeNameKeyName     stringpool.StringGid
}
