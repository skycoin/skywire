//go:build !(tinygo && js)

package cxshell

// shellVariableName is the name of a shell variable as the parsed script
// spells it.
type shellVariableName string
