package buildversion

// ModuleVersionText is a module version of cx as go mod download takes it,
// such as v0.9.1 or a pseudo-version.
type ModuleVersionText string

// versionDevelopment is the version of a build the toolchain stamped no
// module version into, as go build -buildvcs=false or a copy without .git.
const versionDevelopment ModuleVersionText = "(devel)"
