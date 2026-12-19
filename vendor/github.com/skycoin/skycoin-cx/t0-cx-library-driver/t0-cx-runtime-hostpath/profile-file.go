package hostpath

// ProfileFile is a CPU or heap profile that cx writes.
type ProfileFile struct {
	parts pathBaseRelative
}

// ProfileFileNew validates pathText as a host path that names a file.
func ProfileFileNew(pathText string) (ProfileFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return ProfileFile{}, refusal
	}
	return ProfileFile{parts: parts}, nil
}

// Path returns the profile as a host path, for the file log.
func (profileFile ProfileFile) Path() Path {
	return Path(profileFile)
}
