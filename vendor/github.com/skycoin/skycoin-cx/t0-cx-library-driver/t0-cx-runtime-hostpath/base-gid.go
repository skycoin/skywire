package hostpath

// BaseGid is the index of a base directory in the base table of the
// process, see docs/HostPaths.md. It never leaves the process, so it is not
// a tagged CX handle of docs/GidVariants.md.
type BaseGid int32

// BaseGidWorkingDirectory is the base of a relative path, the working
// directory the OS resolves it against. Its relative part is the whole path.
const BaseGidWorkingDirectory BaseGid = 0
