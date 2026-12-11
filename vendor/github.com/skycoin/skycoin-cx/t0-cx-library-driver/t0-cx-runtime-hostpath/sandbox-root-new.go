package hostpath

// SandboxRoot is the host directory that the file opcodes of a running
// program are confined to, from cx --sandbox. The zero value is the working
// directory of the process.
type SandboxRoot struct {
	parts pathBaseRelative
}

// SandboxRootNew validates rootText as a host path. An empty rootText is the
// working directory. The root is a project base, so an absolute path below it
// is checked from the root down.
func SandboxRootNew(rootText string) (SandboxRoot, error) {
	if rootText == "" {
		return SandboxRoot{}, nil
	}
	parts, refusal := pathDirectorySplit(rootText, BaseKindProject)
	if refusal != nil {
		return SandboxRoot{}, refusal
	}
	return SandboxRoot{parts: parts}, nil
}

// Text returns the directory as given, or "." for the working directory.
func (sandboxRoot SandboxRoot) Text() string {
	if sandboxRoot.parts == (pathBaseRelative{}) {
		return "."
	}
	return sandboxRoot.parts.text()
}
