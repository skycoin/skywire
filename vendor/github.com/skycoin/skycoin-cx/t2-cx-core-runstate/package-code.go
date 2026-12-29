package runstate

// PackageCode numbers the packages without a library number that keep state
// for a run.
type PackageCode int

const (
	PackageCodeRegexp PackageCode = iota
	PackageCodeGoStandardLibrary
	PackageCodeCount
)
