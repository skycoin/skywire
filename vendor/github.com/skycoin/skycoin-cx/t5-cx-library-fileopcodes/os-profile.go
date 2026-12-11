//go:build !nocxos

package fileopcodes

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// OsProfile is one running CPU profile, the Gid of its path in
// OsLibraryPool and the function that stops it.
type OsProfile struct {
	OsProfilePath stringpool.StringGid
	OsProfileStop func() error
}
