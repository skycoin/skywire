// Package buildversion reads the version of cx from the build information
// that the Go toolchain stamps into every binary, runtime/debug.BuildInfo.
package buildversion

import (
	"runtime/debug"
)

// ModulePath is the module whose version is the version of cx. It stays an
// untyped constant because it is compared with debug.BuildInfo paths and
// handed to the go command.
const ModulePath = "github.com/skycoin/skycoin-cx"

// VersionText is the version of cx that cx version prints: a module version,
// or (devel) and the commit.
type VersionText string

// ModuleVersionText is a module version of cx as go mod download takes it,
// such as v0.9.1 or a pseudo-version.
type ModuleVersionText string

// CommitTimeText is the vcs.time the toolchain stamped, an RFC 3339 time.
type CommitTimeText string

// GoVersionText is the version of the Go toolchain that built the binary,
// such as go1.24.0.
type GoVersionText string

// versionDevelopment is the version of a build the toolchain stamped no
// module version into, as go build -buildvcs=false or a copy without .git.
const versionDevelopment ModuleVersionText = "(devel)"

// Version returns the version of cx in this binary: the tag of a build at a
// tag, the pseudo-version of go install ...@main or of a build in a git
// checkout, or (devel) and the commit when the toolchain stamped none.
func Version() VersionText {
	buildRecord, found := debug.ReadBuildInfo()
	if !found {
		return VersionText(versionDevelopment)
	}
	return VersionOfBuildRecord(buildRecord)
}

// ModuleVersion returns the module version of cx the toolchain stamped into
// this binary, as go mod download takes it, or "" or (devel) when it stamped
// none. cx cores keys its cache by it.
func ModuleVersion() ModuleVersionText {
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
func ModuleVersionOfBuildRecord(buildRecord *debug.BuildInfo) ModuleVersionText {
	if buildRecord.Main.Path == ModulePath {
		return ModuleVersionText(buildRecord.Main.Version)
	}
	for _, dependency := range buildRecord.Deps {
		if dependency.Path != ModulePath {
			continue
		}
		if dependency.Replace != nil {
			return ModuleVersionText(dependency.Replace.Version)
		}
		return ModuleVersionText(dependency.Version)
	}
	return ""
}

// VersionOfBuildRecord returns the version of cx that buildRecord stamps,
// the module version of ModuleVersionOfBuildRecord, or else (devel) and the
// commit of vcs.revision when there is one.
func VersionOfBuildRecord(buildRecord *debug.BuildInfo) VersionText {
	version := ModuleVersionOfBuildRecord(buildRecord)
	if version != "" && version != versionDevelopment {
		return VersionText(version)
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
		return VersionText(versionDevelopment)
	}
	if modified {
		revision += "+dirty"
	}
	return VersionText(string(versionDevelopment) + " " + revision)
}

// CommitTime returns the time of the cx commit the toolchain stamped into
// this binary, vcs.time, or "" when it stamped none or cx is not the main
// module, whose commit the stamp is.
func CommitTime() CommitTimeText {
	buildRecord, found := debug.ReadBuildInfo()
	if !found || buildRecord.Main.Path != ModulePath {
		return ""
	}
	for _, setting := range buildRecord.Settings {
		if setting.Key == "vcs.time" {
			return CommitTimeText(setting.Value)
		}
	}
	return ""
}

// GoVersion returns the version of the toolchain that built this binary, or
// "" when it stamped none.
func GoVersion() GoVersionText {
	buildRecord, found := debug.ReadBuildInfo()
	if !found {
		return ""
	}
	return GoVersionText(buildRecord.GoVersion)
}
