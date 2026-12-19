package cx

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/skycoin/skycoin-cx/t0-cx-core-digest"
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-runtime-hostpath"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-buildversion"
	"github.com/skycoin/skycoin-cx/t1-cx-tools-corearchive"
)

// coresCommand is the first argument of cx that builds the cx build cores
// into the user cache, see "cx cores" in README.md (decision D233).
const coresCommand = "cores"

// coresCacheName is the directory of the cores under the user cache
// directory of cx.
const coresCacheName = "cores"

// coresBuildFlags are the go build flags of a core, the same in cx cores and
// in make release-archives. -buildvcs=false and -mod=readonly make a core
// built in a checkout and one built in the module cache the same bytes.
var coresBuildFlags = []string{"-trimpath", "-buildvcs=false", "-mod=readonly", "-ldflags=-s"}

// coresMissingHint ends the message of cx build when no core is found.
const coresMissingHint = "run cx cores once to build the cores into the user cache (it needs Go), or make build in a checkout, or give one with --core"

// coresSources are the places cx build looks for a core, in order after
// --core. A field that is empty is skipped, and a directory the system
// gives that is not a valid host path is left empty.
type coresSources struct {
	coresSourcesExecutableDirectory hostpath.CoreDirectory
	coresSourcesArchive             []byte
	coresSourcesCacheDirectory      hostpath.Path
	coresSourcesVersion             buildversion.ModuleVersionText
}

// moduleVersionDevel reports whether version names no source that go can
// download: a build from a checkout, with or without local changes.
func moduleVersionDevel(version buildversion.ModuleVersionText) bool {
	return version == "" || version == "(devel)" || strings.Contains(string(version), "+dirty")
}

// coresCacheKey returns the directory name of the cores of version under the
// cores cache, with the platform, and with suffix when it is not "".
func coresCacheKey(version buildversion.ModuleVersionText, suffix string) string {
	key := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, string(version)) + "-" + runtime.GOOS + "-" + runtime.GOARCH
	if suffix != "" {
		key += "-" + suffix
	}
	return key
}

// coresCacheDirectory returns the cores cache of the user, which holds one
// directory per coresCacheKey.
func coresCacheDirectory() (hostpath.Path, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return hostpath.Path{}, err
	}
	return hostpath.PathNew(filepath.Join(cache, "cx", coresCacheName))
}

// coresCacheKeyDirectory returns the directory of key in the cores cache.
func coresCacheKeyDirectory(cache hostpath.Path, key string) (hostpath.CoreDirectory, error) {
	return hostpath.CoreDirectoryNew(filepath.Join(cache.Text(), key))
}

// buildCorePath returns the core binary to use for a program that enables
// libraries. A --core that names a file is the core, and a directory holds
// the cores by buildCoreFileName. Without --core, cx build looks next to the
// running cx, then in the cores cx carries, then in the cache of cx cores.
func buildCorePath(coreGiven hostpath.Path, libraries []syspackages.PackageLibraryName) (hostpath.Path, string) {
	if coreGiven.Text() != "" {
		return buildCoreGiven(coreGiven, libraries)
	}
	sources := coresSources{coresSourcesArchive: buildCoresArchive(), coresSourcesVersion: buildversion.ModuleVersion()}
	if executable, err := os.Executable(); err == nil {
		if directory, err := hostpath.CoreDirectoryNew(filepath.Dir(executable)); err == nil {
			sources.coresSourcesExecutableDirectory = directory
		}
	}
	if cache, err := coresCacheDirectory(); err == nil {
		sources.coresSourcesCacheDirectory = cache
	}
	return buildCoreFind(sources, libraries)
}

// buildCoreGiven returns the core of --core, a core or a directory of cores.
func buildCoreGiven(coreGiven hostpath.Path, libraries []syspackages.PackageLibraryName) (hostpath.Path, string) {
	if pathStat, err := os.Stat(coreGiven.Text()); err != nil || !pathStat.IsDir() {
		return coreGiven, ""
	}
	corePath, err := coreGiven.CoreDirectory().CoreFileJoin(string(buildCoreFileName(libraries)))
	if err != nil {
		return hostpath.Path{}, fmt.Sprintf("the core %s in --core %s: %v", buildCoreFileName(libraries), coreGiven.Text(), err)
	}
	if _, err := os.Stat(corePath.Text()); err != nil {
		return hostpath.Path{}, fmt.Sprintf("no core %s, which links the enabled libraries the program calls, build the cores with make build or give one with --core", corePath.Text())
	}
	return corePath, ""
}

// buildCoreFind returns the core that links libraries from sources, or the
// problem.
func buildCoreFind(sources coresSources, libraries []syspackages.PackageLibraryName) (hostpath.Path, string) {
	coreFileName := buildCoreFileName(libraries)
	if sources.coresSourcesExecutableDirectory.Text() != "" {
		if corePath, err := sources.coresSourcesExecutableDirectory.CoreFileJoin(string(coreFileName)); err == nil {
			if _, err := os.Stat(corePath.Text()); err == nil {
				return corePath, ""
			}
		}
	}
	if len(sources.coresSourcesArchive) > 0 {
		if sources.coresSourcesCacheDirectory.Text() == "" {
			return hostpath.Path{}, fmt.Sprintf("no user cache directory to unpack the core %s that cx carries into, give a core with --core", coreFileName)
		}
		corePath, err := coresArchiveExtract(sources, coreFileName)
		if err != nil {
			return hostpath.Path{}, fmt.Sprintf("unpacking the core %s that cx carries: %v", coreFileName, err)
		}
		return corePath, ""
	}
	if sources.coresSourcesCacheDirectory.Text() != "" && !moduleVersionDevel(sources.coresSourcesVersion) {
		if directory, err := coresCacheKeyDirectory(sources.coresSourcesCacheDirectory, coresCacheKey(sources.coresSourcesVersion, "")); err == nil {
			if corePath, found := coresCachedVerified(directory, coreFileName, nil); found {
				return corePath, ""
			}
		}
	}
	return hostpath.Path{}, fmt.Sprintf("no core %s, which links the enabled libraries the program calls, next to cx or in the user cache, %s", coreFileName, coresMissingHint)
}

// coresCachedVerified returns the core name of directory when its hash is
// the one of hashes, or of the sums file of directory when hashes is nil.
func coresCachedVerified(directory hostpath.CoreDirectory, coreFileName corearchive.EntryFileName, hashes map[corearchive.EntryFileName]corearchive.EntryHashHexText) (hostpath.Path, bool) {
	if hashes == nil {
		sumsPath, err := directory.CoreFileJoin(string(corearchive.SumsFileName))
		if err != nil {
			return hostpath.Path{}, false
		}
		sums, err := os.ReadFile(sumsPath.Text())
		if err != nil {
			return hostpath.Path{}, false
		}
		if hashes, err = corearchive.SumsParse(sums); err != nil {
			return hostpath.Path{}, false
		}
	}
	corePath, err := directory.CoreFileJoin(string(coreFileName))
	if err != nil {
		return hostpath.Path{}, false
	}
	core, err := os.ReadFile(corePath.Text())
	if err != nil || !corearchive.SumMatches(hashes, coreFileName, core) {
		return hostpath.Path{}, false
	}
	return corePath, true
}

// coresArchiveExtract returns the core name of the archive cx carries,
// unpacked into the cache under the version and the hash of the archive. A
// cached core that does not match the archive is unpacked again.
func coresArchiveExtract(sources coresSources, coreFileName corearchive.EntryFileName) (hostpath.Path, error) {
	archiveHash := digest.CxHashOfBytes(sources.coresSourcesArchive)
	version := sources.coresSourcesVersion
	if moduleVersionDevel(version) {
		version = "devel"
	}
	directory, err := coresCacheKeyDirectory(sources.coresSourcesCacheDirectory, coresCacheKey(version, hex.EncodeToString(archiveHash[:8])))
	if err != nil {
		return hostpath.Path{}, err
	}
	platform, err := corearchive.Platform(sources.coresSourcesArchive)
	if err != nil {
		return hostpath.Path{}, err
	}
	if platform != corearchive.PlatformTextOf(corearchive.PlatformOperatingSystemName(runtime.GOOS), corearchive.PlatformArchitectureName(runtime.GOARCH)) {
		return hostpath.Path{}, fmt.Errorf("cx carries the cores of %s, not of %s, rebuild cx with make build", platform, runtime.GOOS+"/"+runtime.GOARCH)
	}
	hashes, err := corearchive.Sums(sources.coresSourcesArchive)
	if err != nil {
		return hostpath.Path{}, err
	}
	if corePath, found := coresCachedVerified(directory, coreFileName, hashes); found {
		return corePath, nil
	}
	corePath, err := directory.CoreFileJoin(string(coreFileName))
	if err != nil {
		return hostpath.Path{}, err
	}
	core, err := corearchive.CoreExtract(sources.coresSourcesArchive, coreFileName)
	if err != nil {
		return hostpath.Path{}, err
	}
	if err := os.MkdirAll(directory.Text(), 0o755); err != nil {
		return hostpath.Path{}, err
	}
	// Each cx writes its own file and renames it into place, so parallel
	// builds never run a half written core.
	partial, err := os.CreateTemp(directory.Text(), string(coreFileName)+".*.partial")
	if err != nil {
		return hostpath.Path{}, err
	}
	_, writeErr := partial.Write(core)
	closeErr := partial.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = coresExecutableMark(partial.Name())
	}
	if writeErr == nil {
		writeErr = os.Rename(partial.Name(), corePath.Text())
	}
	if writeErr != nil {
		return hostpath.Path{}, errors.Join(writeErr, os.Remove(partial.Name()))
	}
	return corePath, nil
}

// coresRun runs cx cores with args, the arguments after "cores", and returns
// the exit code.
func coresRun(cores *cobra.Command, args []string) int {
	if len(args) > 0 && (command(args[0], "help") || args[0] == "-h") {
		commandHelpOf(cores)
		return valuetypes.CXSuccess
	}
	if len(args) > 0 {
		return coresFail(fmt.Sprintf("cx cores takes no arguments, not %s, see cx cores --help", args[0]))
	}
	if len(buildCoresArchive()) > 0 {
		fmt.Println("cx cores: this cx carries its cores, cx build unpacks them, nothing to do")
		return valuetypes.CXSuccess
	}
	version := buildversion.ModuleVersion()
	if moduleVersionDevel(version) {
		return coresFail(fmt.Sprintf("this cx was built from a checkout (version %q), which go cannot download, run make build in the checkout, which puts the cores next to cx", version))
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		return coresFail("cx cores builds the cores with Go, and there is no go on PATH, install Go or use a release cx, which carries its cores")
	}
	cache, err := coresCacheDirectory()
	if err != nil {
		return coresFail(fmt.Sprintf("no user cache directory for the cores: %v", err))
	}
	directory, err := coresBuild(goTool, version, cache)
	if err != nil {
		return coresFail(err.Error())
	}
	fmt.Printf("cx cores: %d cores of %s %s in %s\n", len(corearchive.LibrarySets), buildversion.ModulePath, version, directory.Text())
	return valuetypes.CXSuccess
}

// coresBuild builds every core of version with goTool from the source in the
// module cache, into the cores cache under cache, and returns the directory.
func coresBuild(goTool string, version buildversion.ModuleVersionText, cache hostpath.Path) (directory hostpath.CoreDirectory, err error) {
	directory, err = coresCacheKeyDirectory(cache, coresCacheKey(version, ""))
	if err != nil {
		return hostpath.CoreDirectory{}, err
	}
	if err := os.MkdirAll(cache.Text(), 0o755); err != nil {
		return hostpath.CoreDirectory{}, err
	}
	scratch, err := os.MkdirTemp(cache.Text(), "build-*")
	if err != nil {
		return hostpath.CoreDirectory{}, err
	}
	// After the rename into place there is nothing left to remove.
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	environment := append(os.Environ(), "GOWORK=off", "GOFLAGS=", "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)

	fmt.Fprintf(os.Stderr, "cx cores: go mod download %s@%s\n", buildversion.ModulePath, version)
	download := exec.Command(goTool, "mod", "download", buildversion.ModulePath+"@"+string(version))
	download.Dir, download.Env, download.Stdout, download.Stderr = scratch, environment, os.Stderr, os.Stderr
	if err := download.Run(); err != nil {
		return hostpath.CoreDirectory{}, fmt.Errorf("go mod download %s@%s: %v", buildversion.ModulePath, version, err)
	}
	// encoding/json is not used outside the t0 tools (skycoin-cx#509), so the
	// module directory comes from go list instead of go mod download -json.
	list := exec.Command(goTool, "list", "-m", "-f", "{{.Dir}}", buildversion.ModulePath+"@"+string(version))
	list.Dir, list.Env, list.Stderr = scratch, environment, os.Stderr
	listed, err := list.Output()
	moduleDirectory := strings.TrimSpace(string(listed))
	if err != nil || moduleDirectory == "" {
		return hostpath.CoreDirectory{}, fmt.Errorf("go list -m %s@%s gave no module directory: %v", buildversion.ModulePath, version, err)
	}

	cores := map[corearchive.EntryFileName][]byte{}
	for _, libraries := range corearchive.LibrarySets {
		coreFileName := buildCoreFileName(libraries)
		tags := append([]string{"netgo", "osusergo", "cxcore"}, corearchive.LibraryTags(libraries)...)
		if valuetypes.PointerSizeBytes == 8 {
			tags = append(tags, "ptr64")
		}
		arguments := append(append([]string{"build"}, coresBuildFlags...), "-tags="+strings.Join(tags, " "), "-o", filepath.Join(scratch, string(coreFileName)), "./t6-cx-command-core")
		fmt.Fprintf(os.Stderr, "cx cores: go %s\n", strings.Join(arguments, " "))
		build := exec.Command(goTool, arguments...)
		build.Dir, build.Env, build.Stdout, build.Stderr = moduleDirectory, environment, os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			return hostpath.CoreDirectory{}, fmt.Errorf("building the core %s: %v", coreFileName, err)
		}
		core, err := os.ReadFile(filepath.Join(scratch, string(coreFileName)))
		if err != nil {
			return hostpath.CoreDirectory{}, err
		}
		cores[coreFileName] = core
	}
	if err := os.WriteFile(filepath.Join(scratch, string(corearchive.SumsFileName)), corearchive.SumsFormat(cores), 0o644); err != nil {
		return hostpath.CoreDirectory{}, err
	}
	if err := os.RemoveAll(directory.Text()); err != nil {
		return hostpath.CoreDirectory{}, err
	}
	if err := os.Rename(scratch, directory.Text()); err != nil {
		return hostpath.CoreDirectory{}, err
	}
	return directory, nil
}

func coresFail(failureText string) int {
	fmt.Fprintf(os.Stderr, "cx cores: %s\n", failureText)
	return valuetypes.CXCompilationError
}

// commandCores returns cx cores, which takes no arguments but the help.
func commandCores() *cobra.Command {
	command := &cobra.Command{
		Use:   coresCommand,
		Short: "Build the cx build cores into the user cache, for a cx from go install",
		Long: `Builds the cx build cores, ` + buildCoreName + ` and one per set of system libraries,
for this platform into the user cache, where cx build finds them. A cx
installed with go install github.com/skycoin/skycoin-cx@latest carries no
cores and needs this once per version. It runs go mod download for the
version of cx, from its build information, and go build of each core in the
module cache, with the flags of the release, so the cores are the ones a
release cx carries. It needs Go on PATH. A release cx, or cx from make
build, needs no cx cores.`,
		DisableFlagParsing:    true,
		DisableFlagsInUseLine: true,
		Run:                   commandExitRun(coresRun),
	}
	helpFlags := flag.NewFlagSet(command.Name(), flag.ContinueOnError)
	helpFlags.Bool("help", false, "Print this help")
	command.Flags().AddFlagSet(commandFlagsFromGo(helpFlags, map[string]string{"help": "h"}))
	return command
}

// coresExecutableMark makes the core at path executable, as go build leaves
// it.
func coresExecutableMark(path string) error {
	core, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(core.Chmod(0o755), core.Close())
}
