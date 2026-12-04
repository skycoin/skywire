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
// --core. A field that is empty is skipped.
type coresSources struct {
	coresSourcesExecutableDirectory string
	coresSourcesArchive             []byte
	coresSourcesCacheDirectory      string
	coresSourcesVersion             string
}

// moduleVersionDevel reports whether version names no source that go can
// download: a build from a checkout, with or without local changes.
func moduleVersionDevel(version string) bool {
	return version == "" || version == "(devel)" || strings.Contains(version, "+dirty")
}

// coresCacheKey returns the directory name of the cores of version under the
// cores cache, with the platform, and with suffix when it is not "".
func coresCacheKey(version string, suffix string) string {
	key := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, version) + "-" + runtime.GOOS + "-" + runtime.GOARCH
	if suffix != "" {
		key += "-" + suffix
	}
	return key
}

// coresCacheDirectory returns the cores cache of the user, which holds one
// directory per coresCacheKey.
func coresCacheDirectory() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "cx", coresCacheName), nil
}

// buildCorePath returns the core binary to use for a program that enables
// libraries. A path that names a file is the core, and a directory holds the
// cores by buildCoreFileName. Without a path, cx build looks next to the
// running cx, then in the cores cx carries, then in the cache of cx cores.
func buildCorePath(path string, libraries []syspackages.PackageLibraryName) (string, string) {
	if path != "" {
		return buildCoreGiven(path, libraries)
	}
	sources := coresSources{coresSourcesArchive: buildCoresArchive(), coresSourcesVersion: string(buildversion.ModuleVersion())}
	if executable, err := os.Executable(); err == nil {
		sources.coresSourcesExecutableDirectory = filepath.Dir(executable)
	}
	if cache, err := coresCacheDirectory(); err == nil {
		sources.coresSourcesCacheDirectory = cache
	}
	return buildCoreFind(sources, libraries)
}

// buildCoreGiven returns the core of --core path, a core or a directory of
// cores.
func buildCoreGiven(path string, libraries []syspackages.PackageLibraryName) (string, string) {
	if pathStat, err := os.Stat(path); err != nil || !pathStat.IsDir() {
		return path, ""
	}
	corePath := filepath.Join(path, string(buildCoreFileName(libraries)))
	if _, err := os.Stat(corePath); err != nil {
		return "", fmt.Sprintf("no core %s, which links the enabled libraries the program calls, build the cores with make build or give one with --core", corePath)
	}
	return corePath, ""
}

// buildCoreFind returns the core that links libraries from sources, or the
// problem.
func buildCoreFind(sources coresSources, libraries []syspackages.PackageLibraryName) (string, string) {
	name := buildCoreFileName(libraries)
	if sources.coresSourcesExecutableDirectory != "" {
		corePath := filepath.Join(sources.coresSourcesExecutableDirectory, string(name))
		if _, err := os.Stat(corePath); err == nil {
			return corePath, ""
		}
	}
	if len(sources.coresSourcesArchive) > 0 {
		if sources.coresSourcesCacheDirectory == "" {
			return "", fmt.Sprintf("no user cache directory to unpack the core %s that cx carries into, give a core with --core", name)
		}
		corePath, err := coresArchiveExtract(sources, name)
		if err != nil {
			return "", fmt.Sprintf("unpacking the core %s that cx carries: %v", name, err)
		}
		return corePath, ""
	}
	if sources.coresSourcesCacheDirectory != "" && !moduleVersionDevel(sources.coresSourcesVersion) {
		directory := filepath.Join(sources.coresSourcesCacheDirectory, coresCacheKey(sources.coresSourcesVersion, ""))
		if corePath, found := coresCachedVerified(directory, name, nil); found {
			return corePath, ""
		}
	}
	return "", fmt.Sprintf("no core %s, which links the enabled libraries the program calls, next to cx or in the user cache, %s", name, coresMissingHint)
}

// coresCachedVerified returns the core name of directory when its hash is
// the one of hashes, or of the sums file of directory when hashes is nil.
func coresCachedVerified(directory string, name corearchive.EntryFileName, hashes map[corearchive.EntryFileName]corearchive.EntryHashHexText) (string, bool) {
	if hashes == nil {
		sums, err := os.ReadFile(filepath.Join(directory, string(corearchive.SumsFileName)))
		if err != nil {
			return "", false
		}
		if hashes, err = corearchive.SumsParse(sums); err != nil {
			return "", false
		}
	}
	corePath := filepath.Join(directory, string(name))
	core, err := os.ReadFile(corePath)
	if err != nil || !corearchive.SumMatches(hashes, name, core) {
		return "", false
	}
	return corePath, true
}

// coresArchiveExtract returns the core name of the archive cx carries,
// unpacked into the cache under the version and the hash of the archive. A
// cached core that does not match the archive is unpacked again.
func coresArchiveExtract(sources coresSources, name corearchive.EntryFileName) (string, error) {
	archiveHash := digest.CxHashOfBytes(sources.coresSourcesArchive)
	version := sources.coresSourcesVersion
	if moduleVersionDevel(version) {
		version = "devel"
	}
	directory := filepath.Join(sources.coresSourcesCacheDirectory, coresCacheKey(version, hex.EncodeToString(archiveHash[:8])))
	platform, err := corearchive.Platform(sources.coresSourcesArchive)
	if err != nil {
		return "", err
	}
	if platform != corearchive.PlatformTextOf(corearchive.PlatformOperatingSystemName(runtime.GOOS), corearchive.PlatformArchitectureName(runtime.GOARCH)) {
		return "", fmt.Errorf("cx carries the cores of %s, not of %s, rebuild cx with make build", platform, runtime.GOOS+"/"+runtime.GOARCH)
	}
	hashes, err := corearchive.Sums(sources.coresSourcesArchive)
	if err != nil {
		return "", err
	}
	if corePath, found := coresCachedVerified(directory, name, hashes); found {
		return corePath, nil
	}
	core, err := corearchive.CoreExtract(sources.coresSourcesArchive, name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", err
	}
	// Each cx writes its own file and renames it into place, so parallel
	// builds never run a half written core.
	partial, err := os.CreateTemp(directory, string(name)+".*.partial")
	if err != nil {
		return "", err
	}
	_, writeErr := partial.Write(core)
	closeErr := partial.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = coresExecutableMark(partial.Name())
	}
	corePath := filepath.Join(directory, string(name))
	if writeErr == nil {
		writeErr = os.Rename(partial.Name(), corePath)
	}
	if writeErr != nil {
		return "", errors.Join(writeErr, os.Remove(partial.Name()))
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
	version := string(buildversion.ModuleVersion())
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
	fmt.Printf("cx cores: %d cores of %s %s in %s\n", len(corearchive.LibrarySets), buildversion.ModulePath, version, directory)
	return valuetypes.CXSuccess
}

// coresBuild builds every core of version with goTool from the source in the
// module cache, into the cores cache under cache, and returns the directory.
func coresBuild(goTool string, version string, cache string) (directory string, err error) {
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp(cache, "build-*")
	if err != nil {
		return "", err
	}
	// After the rename into place there is nothing left to remove.
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	environment := append(os.Environ(), "GOWORK=off", "GOFLAGS=", "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)

	fmt.Fprintf(os.Stderr, "cx cores: go mod download %s@%s\n", buildversion.ModulePath, version)
	download := exec.Command(goTool, "mod", "download", buildversion.ModulePath+"@"+version)
	download.Dir, download.Env, download.Stdout, download.Stderr = scratch, environment, os.Stderr, os.Stderr
	if err := download.Run(); err != nil {
		return "", fmt.Errorf("go mod download %s@%s: %v", buildversion.ModulePath, version, err)
	}
	// encoding/json is not used outside the t0 tools (skycoin-cx#509), so the
	// module directory comes from go list instead of go mod download -json.
	list := exec.Command(goTool, "list", "-m", "-f", "{{.Dir}}", buildversion.ModulePath+"@"+version)
	list.Dir, list.Env, list.Stderr = scratch, environment, os.Stderr
	listed, err := list.Output()
	moduleDirectory := strings.TrimSpace(string(listed))
	if err != nil || moduleDirectory == "" {
		return "", fmt.Errorf("go list -m %s@%s gave no module directory: %v", buildversion.ModulePath, version, err)
	}

	cores := map[corearchive.EntryFileName][]byte{}
	for _, libraries := range corearchive.LibrarySets {
		name := buildCoreFileName(libraries)
		tags := append([]string{"netgo", "osusergo", "cxcore"}, corearchive.LibraryTags(libraries)...)
		if valuetypes.PointerSize == 8 {
			tags = append(tags, "ptr64")
		}
		arguments := append(append([]string{"build"}, coresBuildFlags...), "-tags="+strings.Join(tags, " "), "-o", filepath.Join(scratch, string(name)), "./t6-cx-command-core")
		fmt.Fprintf(os.Stderr, "cx cores: go %s\n", strings.Join(arguments, " "))
		build := exec.Command(goTool, arguments...)
		build.Dir, build.Env, build.Stdout, build.Stderr = moduleDirectory, environment, os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			return "", fmt.Errorf("building the core %s: %v", name, err)
		}
		core, err := os.ReadFile(filepath.Join(scratch, string(name)))
		if err != nil {
			return "", err
		}
		cores[name] = core
	}
	if err := os.WriteFile(filepath.Join(scratch, string(corearchive.SumsFileName)), corearchive.SumsFormat(cores), 0o644); err != nil {
		return "", err
	}
	directory = filepath.Join(cache, coresCacheKey(version, ""))
	if err := os.RemoveAll(directory); err != nil {
		return "", err
	}
	if err := os.Rename(scratch, directory); err != nil {
		return "", err
	}
	return directory, nil
}

func coresFail(message string) int {
	fmt.Fprintf(os.Stderr, "cx cores: %s\n", message)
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
