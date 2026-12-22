// Package gostd binds functions of the Go standard library for CX, such as
// math as sys/gomath and strings as sys/gostrings. t0-cx-tools-gobindings
// writes the _gen.go files from package-list.txt, see
// docs/GoStandardLibrary.md. A Go []string is a CX []str and a [][]byte a
// CX [][]ui8, converted by binding-slice-convert.go. A Go object such as a
// *strings.Builder stays in the table of object-reference-table.go, and CX
// holds an i32 reference to it. Each function reads only its inputs, so
// the library has no --enable name.
package gostd
