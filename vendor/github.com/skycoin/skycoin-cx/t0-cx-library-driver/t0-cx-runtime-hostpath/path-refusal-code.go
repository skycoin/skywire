package hostpath

// PathRefusalCode is the rule a host path broke.
type PathRefusalCode int

// The rules of the constructors of this package.
const (
	PathRefusalCodeEmpty PathRefusalCode = iota + 1
	PathRefusalCodeTooLong
	PathRefusalCodeNul
	PathRefusalCodeDirectory
	PathRefusalCodeElementUnsafe
	PathRefusalCodeByteOutsidePrintableAscii
)
