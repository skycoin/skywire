package hostpath

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// baseTable holds every base of the process, indexed by BaseGid. Row 0 is
// BaseGidWorkingDirectory, whose text is empty.
// VIOLATION: state outside State. Owner: t0-cx-core-hostpath; the bases are host state shared by every program of the process.
// VIOLATION HOST-009: H, one table of host paths for all programs, it reads the working directory and warns on
// stderr. It moves to cx-host.
var baseTable = struct {
	lock                 sync.Mutex
	rows                 []baseRow
	gidOfRow             map[baseRow]BaseGid
	warnedText           map[string]bool
	warningWriter        io.Writer
	workingDirectoryRead func() (string, error)
}{
	rows:                 []baseRow{{}},
	gidOfRow:             map[baseRow]BaseGid{},
	warnedText:           map[string]bool{},
	warningWriter:        os.Stderr,
	workingDirectoryRead: os.Getwd,
}

// baseTextOf returns the text of the base gid, "" for the working directory.
func baseTextOf(gid BaseGid) string {
	baseTable.lock.Lock()
	defer baseTable.lock.Unlock()
	return baseTable.rows[gid].baseText
}

// baseRegister returns the Gid of the base baseText of kind, adding it on
// first use. A base may hold bytes that are not printable ASCII. Its text up
// to the end of the element of the first such byte is warned about once,
// as Synth set on 2026-12-09 (dev group), so bases below it do not repeat it.
func baseRegister(baseText string, kind BaseKind) BaseGid {
	baseTable.lock.Lock()
	defer baseTable.lock.Unlock()
	row := baseRow{baseText: baseText, baseKind: kind}
	if gid, found := baseTable.gidOfRow[row]; found {
		return gid
	}
	gid := BaseGid(len(baseTable.rows))
	baseTable.rows = append(baseTable.rows, row)
	baseTable.gidOfRow[row] = gid
	if warningPrefixText := baseWarningPrefix(baseText); warningPrefixText != "" && !baseTable.warnedText[warningPrefixText] {
		baseTable.warnedText[warningPrefixText] = true
		if _, err := fmt.Fprintf(baseTable.warningWriter, "warning: host path %q holds bytes that are not printable ASCII, which are allowed only above the project and working folder, see docs/HostPaths.md\n", warningPrefixText); err != nil {
			// The warning is advice, so a closed stderr does not refuse the path.
			return gid
		}
	}
	return gid
}

// baseWorkingDirectoryRegister registers the working directory as a
// project base, so its warning prints for a relative path too.
func baseWorkingDirectoryRegister() {
	if workingDirectoryText, err := baseTable.workingDirectoryRead(); err == nil && filepath.IsAbs(workingDirectoryText) && strings.IndexByte(workingDirectoryText, 0) < 0 {
		baseRegister(workingDirectoryText, BaseKindProject)
	}
}

// baseProjectFind returns the longest project base that holds the absolute
// pathText, and false when none does.
func baseProjectFind(pathText string) (BaseGid, bool) {
	baseTable.lock.Lock()
	defer baseTable.lock.Unlock()
	foundGid, foundByteCount := BaseGidWorkingDirectory, -1
	for index, row := range baseTable.rows {
		if row.baseKind == BaseKindProject && len(row.baseText) > foundByteCount && baseHolds(row.baseText, pathText) {
			foundGid, foundByteCount = BaseGid(index), len(row.baseText)
		}
	}
	return foundGid, foundByteCount >= 0
}

// baseHolds reports whether pathText is baseText or a path below it.
func baseHolds(baseText string, pathText string) bool {
	if !strings.HasPrefix(pathText, baseText) {
		return false
	}
	if len(pathText) == len(baseText) || strings.ContainsRune(pathSeparators, rune(baseText[len(baseText)-1])) {
		return true
	}
	return strings.ContainsRune(pathSeparators, rune(pathText[len(baseText)]))
}

// baseWarningPrefix returns baseText up to the end of its first element that
// holds a byte that is not printable ASCII, or "" when it has none.
func baseWarningPrefix(baseText string) string {
	index := pathByteOutsidePrintableAsciiIndexFind(baseText)
	if index < 0 {
		return ""
	}
	if separatorIndex := strings.IndexAny(baseText[index:], pathSeparators); separatorIndex >= 0 {
		return baseText[:index+separatorIndex]
	}
	return baseText
}
