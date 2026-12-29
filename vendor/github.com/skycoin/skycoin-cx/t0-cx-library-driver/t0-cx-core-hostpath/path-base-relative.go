package hostpath

// pathBaseRelative is a host path as the base it is below and the part
// relative to that base. The path is the base text followed by relativeText,
// byte for byte as it was given. The zero value is no path.
type pathBaseRelative struct {
	baseGid      BaseGid
	relativeText string
}

// text returns the whole path, for the os and filepath calls.
func (parts pathBaseRelative) text() string {
	if parts.baseGid == BaseGidWorkingDirectory {
		return parts.relativeText
	}
	return baseTextOf(parts.baseGid) + parts.relativeText
}
