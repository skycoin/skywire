//go:build cxcoresembedded

package cx

import "embed"

// buildCoresFiles holds build_cores/build_cores.tar.zst, the core archive of
// this platform, which make build and make release-archives write before they
// build cx (decision D233). The archive is not committed, and the README
// beside it keeps the pattern matching without it.
//
//go:embed build_cores
var buildCoresFiles embed.FS

// buildCoresArchive returns the core archive cx carries, or nil.
func buildCoresArchive() []byte {
	archive, err := buildCoresFiles.ReadFile("build_cores/build_cores.tar.zst")
	if err != nil {
		return nil
	}
	return archive
}
