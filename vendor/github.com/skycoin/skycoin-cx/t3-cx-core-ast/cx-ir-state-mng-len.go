package ast

import (
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
)

// CxIrStateMngLen is the type tag of one manager's objects and its LiveCount,
// for the teardown test. objmodel.GidTypeTagNameTable names the tag.
type CxIrStateMngLen struct {
	TypeTag   objmodel.TypeTag
	LiveCount int
}
