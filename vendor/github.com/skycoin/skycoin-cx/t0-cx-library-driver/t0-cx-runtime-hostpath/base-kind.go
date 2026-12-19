package hostpath

// BaseKind says whether an absolute path below a base is split at it.
type BaseKind uint8

const (
	// BaseKindProject is a project or working folder. An absolute path below
	// it is split there, so the part below it is checked.
	BaseKindProject BaseKind = iota + 1
	// BaseKindSystem is a directory the system gives, such as TMPDIR or the
	// user cache. Only a path joined to it by its Gid is below it.
	BaseKindSystem
)
