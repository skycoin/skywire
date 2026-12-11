package corearchive

// EntryFileName is the file name of an archive entry, a core, the sums file
// or the platform file, and of the same file beside the cores on disk.
type EntryFileName string

// CoreName starts the file name of every core, see FileName.
const CoreName EntryFileName = "cx-core"

// SumsFileName is the first entry of an archive and the file beside the
// cores that cx cores builds: one line per core, its BLAKE3-256 in hex, two
// spaces and its file name.
const SumsFileName EntryFileName = "cx-core.sums"

// PlatformFileName is the first entry of an archive, the GOOS and GOARCH of
// its cores as goos/goarch.
const PlatformFileName EntryFileName = "cx-core.platform"
