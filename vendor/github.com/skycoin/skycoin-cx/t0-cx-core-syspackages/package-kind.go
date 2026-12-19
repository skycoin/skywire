package syspackages

// PackageKind says whether a built-in package touches host state, see
// docs/Libraries.md.
type PackageKind uint8

// Package kinds.
const (
	PackageKindNone PackageKind = iota
	// PackageKindSystem reaches host state: the network, files, the GPU and
	// windows, audio, processes, the terminal, the clock, the environment or
	// the shell. Only these issue the host commands of docs/Sandbox.md.
	PackageKindSystem
	// PackageKindUtility is a computation inside the program, such as text,
	// encoding, hashing, parsing or reading the program itself.
	PackageKindUtility
)

// PackageKindOf returns the kind of the built-in package packageName, without
// SysPrefix, and PackageKindNone when packageName is not built in.
func PackageKindOf(packageName PackageName) PackageKind {
	for _, class := range PackageClassTable {
		if class.PackageClassName == packageName {
			return class.PackageClassKind
		}
	}
	return PackageKindNone
}
