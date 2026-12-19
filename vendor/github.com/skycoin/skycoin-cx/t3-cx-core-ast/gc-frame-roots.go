package ast

import (
	gc "github.com/skycoin/skycoin-cx/t2-cx-runtime-gc"
)

// GCFrameRoots are the roots of the frame of a function, built from
// GCFrameRootsCount entries of its ListOfSlots and ListOfPointers.
type GCFrameRoots struct {
	GCFrameRootsRoots []gc.Root
	GCFrameRootsCount int
}
