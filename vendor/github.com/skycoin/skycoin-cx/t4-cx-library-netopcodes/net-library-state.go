package netopcodes

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// NetLibraryState is the state the net library keeps in this package, its
// one global beside the sockets of networkbatch, see D139 on #412.
// NetLibraryCallPool holds the address of one opcode call and is reset when
// the call starts.
type NetLibraryState struct {
	NetLibraryCallPool stringpool.StringPool
}
