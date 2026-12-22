//go:build cxcore && !cxcorelibrarynet

package ast

// ProgramNetState is empty in a core built without cxcorelibrarynet, which
// links no socket code.
type ProgramNetState = struct{}

// programNetStop does nothing in a core built without cxcorelibrarynet.
func programNetStop(*CXProgram) {}
