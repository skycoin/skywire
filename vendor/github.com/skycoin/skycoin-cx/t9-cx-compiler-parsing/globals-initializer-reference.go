package parsing

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// globalsInitializerReference is a global that an initializer or a function
// refers to, through the functions of globalsInitializerReferenceVia.
type globalsInitializerReference struct {
	globalsInitializerReferenceName stringpool.StringGid
	globalsInitializerReferenceVia  []stringpool.StringGid
}
