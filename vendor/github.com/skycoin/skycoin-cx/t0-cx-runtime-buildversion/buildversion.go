// Package buildversion reads the version of cx from the build information
// that the Go toolchain stamps into every binary, runtime/debug.BuildInfo.
package buildversion

import (
	"runtime/debug"
)

// ModulePath is the module whose version is the version of cx.
const ModulePath = "github.com/skycoin/skycoin-cx"

// versionDevelopment is the version of a build the toolchain stamped no
// module version into, as go build -buildvcs=false or a copy without .git.
const versionDevelopment = "(devel)"

// Version returns the version of cx in this binary: the tag of a build at a
// tag, the pseudo-version of go install ...@main or of a build in a git
// checkout, or (devel) and the commit when the toolchain stamped none.
func Version() string {
	buildRecord, found := debug.ReadBuildInfo()
	if !found {
		return versionDevelopment
	}
	return VersionOfBuildRecord(buildRecord)
}

// ModuleVersion returns the module version of cx the toolchain stamped into
// this binary, as go mod download takes it, or "" or (devel) when it stamped
// none. cx cores keys its cache by it.
func ModuleVersion() string {
	buildRecord, found := debug.ReadBuildInfo()
	if !found {
		return ""
	}
	return ModuleVersionOfBuildRecord(buildRecord)
}

// ModuleVersionOfBuildRecord returns the module version of cx in
// buildRecord: the main module when it is cx, or else cx as a dependency, as
// when skywire links the cx commands. A dependency replaced by a directory
// has the version "".
func ModuleVersionOfBuildRecord(buildRecord *debug.BuildInfo) string {
	if buildRecord.Main.Path == ModulePath {
		return buildRecord.Main.Version
	}
	for _, dependency := range buildRecord.Deps {
		if dependency.Path != ModulePath {
			continue
		}
		if dependency.Replace != nil {
			return dependency.Replace.Version
		}
		return dependency.Version
	}
	return ""
}

// VersionOfBuildRecord returns the version of cx that buildRecord stamps,
// the module version of ModuleVersionOfBuildRecord, or else (devel) and the
// commit of vcs.revision when there is one.
func VersionOfBuildRecord(buildRecord *debug.BuildInfo) string {
	version := ModuleVersionOfBuildRecord(buildRecord)
	if version != "" && version != versionDevelopment {
		return version
	}
	revision, modified := "", false
	for _, setting := range buildRecord.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if revision == "" {
		return versionDevelopment
	}
	if modified {
		revision += "+dirty"
	}
	return versionDevelopment + " " + revision
}

// CommitTime returns the time of the cx commit the toolchain stamped into
// this binary, vcs.time, or "" when it stamped none or cx is not the main
// module, whose commit the stamp is.
func CommitTime() string {
	buildRecord, found := debug.ReadBuildInfo()
	if !found || buildRecord.Main.Path != ModulePath {
		return ""
	}
	for _, setting := range buildRecord.Settings {
		if setting.Key == "vcs.time" {
			return setting.Value
		}
	}
	return ""
}

// GoVersion returns the version of the toolchain that built this binary, or
// "" when it stamped none.
func GoVersion() string {
	buildRecord, found := debug.ReadBuildInfo()
	if !found {
		return ""
	}
	return buildRecord.GoVersion
}
