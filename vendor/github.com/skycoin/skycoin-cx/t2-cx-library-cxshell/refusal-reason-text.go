//go:build !(tinygo && js)

package cxshell

// refusalReasonText says why cxshell refuses a script or a command.
type refusalReasonText string
