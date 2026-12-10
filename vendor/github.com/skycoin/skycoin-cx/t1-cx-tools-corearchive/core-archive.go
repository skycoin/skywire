// Package corearchive writes and reads the core archive, the cx build cores
// of one platform as one zstd compressed tar stream (decision D233). The
// cores share most of their code, so one solid stream is about an eighth of
// their size, where each compressed alone is about a third.
package corearchive

import (
	"archive/tar"
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/klauspost/compress/zstd"

	"github.com/skycoin/skycoin-cx/t0-cx-core-digest"
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-hostpath"
)

// EntryFileName is the file name of an archive entry, a core, the sums file
// or the platform file, and of the same file beside the cores on disk.
type EntryFileName string

// EntryHashHexText is the BLAKE3-256 of an entry in hex, as the sums file
// spells it.
type EntryHashHexText string

// PlatformText is the GOOS and GOARCH of the cores of an archive, as
// goos/goarch.
type PlatformText string

// PlatformOperatingSystemName is a GOOS, such as linux or windows.
type PlatformOperatingSystemName string

// PlatformArchitectureName is a GOARCH, such as amd64.
type PlatformArchitectureName string

// CoreName starts the file name of every core, see FileName.
const CoreName EntryFileName = "cx-core"

// SumsFileName is the first entry of an archive and the file beside the
// cores that cx cores builds: one line per core, its BLAKE3-256 in hex, two
// spaces and its file name.
const SumsFileName EntryFileName = "cx-core.sums"

// PlatformFileName is the first entry of an archive, the GOOS and GOARCH of
// its cores as goos/goarch.
const PlatformFileName EntryFileName = "cx-core.platform"

// windowBytes is the zstd window. A core is about 5.5 MB, so the window holds
// the previous cores, and the decoder never keeps more than this in memory.
const windowBytes = 32 << 20

// LibrarySets are the system library sets of the cx build cores, one core
// each, in the order and spelling of CORE_LIBRARY_SETS in the Makefile.
var LibrarySets = [][]syspackages.PackageLibraryName{
	{}, {"file"}, {"net"}, {"osproc"}, {"file", "net"}, {"file", "osproc"}, {"net", "osproc"}, {"file", "net", "osproc"},
	{"cipher"}, {"file", "cipher"}, {"net", "cipher"}, {"osproc", "cipher"}, {"file", "net", "cipher"}, {"file", "osproc", "cipher"}, {"net", "osproc", "cipher"}, {"file", "net", "osproc", "cipher"},
}

// FileName returns the file name of the core that links exactly libraries,
// in number order, for goos: cx-core, then -<library> for each, so
// cx-core-file-net links file and net.
func FileName(libraries []syspackages.PackageLibraryName, goos PlatformOperatingSystemName) EntryFileName {
	coreFileName := CoreName
	for _, library := range libraries {
		coreFileName += "-" + EntryFileName(library)
	}
	if goos == "windows" {
		coreFileName += ".exe"
	}
	return coreFileName
}

// LibraryTags returns the go build tags that select libraries in
// t6-cx-command-core, cxcorelibrary<library> for each.
func LibraryTags(libraries []syspackages.PackageLibraryName) []string {
	tags := make([]string, 0, len(libraries))
	for _, library := range libraries {
		tags = append(tags, "cxcorelibrary"+string(library))
	}
	return tags
}

// SumsFormat returns the sums file of cores, a map of file name to file.
func SumsFormat(cores map[EntryFileName][]byte) []byte {
	coreFileNames := make([]EntryFileName, 0, len(cores))
	for coreFileName := range cores {
		coreFileNames = append(coreFileNames, coreFileName)
	}
	sort.Slice(coreFileNames, func(left, right int) bool { return coreFileNames[left] < coreFileNames[right] })
	var sums bytes.Buffer
	for _, coreFileName := range coreFileNames {
		hash := digest.CxHashOfBytes(cores[coreFileName])
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(hash[:]), coreFileName)
	}
	return sums.Bytes()
}

// SumsParse returns the hash in hex of each file name of a sums file.
func SumsParse(sums []byte) (map[EntryFileName]EntryHashHexText, error) {
	hashes := map[EntryFileName]EntryHashHexText{}
	for _, line := range bytes.Split(bytes.TrimSuffix(sums, []byte("\n")), []byte("\n")) {
		hash, coreFileName, found := bytes.Cut(line, []byte("  "))
		if !found || len(hash) != 2*digest.CxHashSizeBytes || len(coreFileName) == 0 {
			return nil, fmt.Errorf("%s: bad line %q", SumsFileName, line)
		}
		hashes[EntryFileName(coreFileName)] = EntryHashHexText(hash)
	}
	return hashes, nil
}

// SumMatches reports whether core is the file coreFileName of hashes.
func SumMatches(hashes map[EntryFileName]EntryHashHexText, coreFileName EntryFileName, core []byte) bool {
	hash := digest.CxHashOfBytes(core)
	return hashes[coreFileName] != "" && hashes[coreFileName] == EntryHashHexText(hex.EncodeToString(hash[:]))
}

// Write writes the archive of the cores of directory for goos and goarch,
// every core of LibrarySets, to w. The same cores always give the same
// archive.
func Write(w io.Writer, directory hostpath.CoreDirectory, goos PlatformOperatingSystemName, goarch PlatformArchitectureName) error {
	cores := map[EntryFileName][]byte{}
	var coreFileNames []EntryFileName
	for _, libraries := range LibrarySets {
		coreFileName := FileName(libraries, goos)
		corePath, err := directory.CoreFileJoin(string(coreFileName))
		if err != nil {
			return err
		}
		core, err := os.ReadFile(corePath.Text())
		if err != nil {
			return err
		}
		cores[coreFileName] = core
		coreFileNames = append(coreFileNames, coreFileName)
	}
	encoder, err := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithWindowSize(windowBytes), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	archive := tar.NewWriter(encoder)
	entryWrite := func(entryFileName EntryFileName, mode int64, content []byte) error {
		header := &tar.Header{Name: string(entryFileName), Mode: mode, Size: int64(len(content)), Format: tar.FormatUSTAR}
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		_, err := archive.Write(content)
		return err
	}
	if err := entryWrite(PlatformFileName, 0o644, []byte(PlatformTextOf(goos, goarch)+"\n")); err != nil {
		return err
	}
	if err := entryWrite(SumsFileName, 0o644, SumsFormat(cores)); err != nil {
		return err
	}
	for _, coreFileName := range coreFileNames {
		if err := entryWrite(coreFileName, 0o755, cores[coreFileName]); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return encoder.Close()
}

// errEntryMissing is the error of CoreExtract for an entry the archive lacks.
var errEntryMissing = errors.New("not in the core archive")

// entryRead returns the entry entryFileName of archive, reading the stream
// only up to it.
func entryRead(archive []byte, entryFileName EntryFileName) ([]byte, error) {
	decoder, err := zstd.NewReader(bytes.NewReader(archive), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(windowBytes))
	if err != nil {
		return nil, err
	}
	defer decoder.Close()
	entries := tar.NewReader(decoder)
	for {
		header, err := entries.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s: %w", entryFileName, errEntryMissing)
		}
		if err != nil {
			return nil, fmt.Errorf("core archive: %w", err)
		}
		if EntryFileName(header.Name) == entryFileName {
			return io.ReadAll(entries)
		}
	}
}

// Platform returns the goos/goarch of the cores of archive.
func Platform(archive []byte) (PlatformText, error) {
	platform, err := entryRead(archive, PlatformFileName)
	return PlatformText(bytes.TrimSuffix(platform, []byte("\n"))), err
}

// PlatformTextOf returns the platform text of goos and goarch, goos/goarch.
func PlatformTextOf(goos PlatformOperatingSystemName, goarch PlatformArchitectureName) PlatformText {
	return PlatformText(goos) + "/" + PlatformText(goarch)
}

// Sums returns the hashes of the sums file of archive.
func Sums(archive []byte) (map[EntryFileName]EntryHashHexText, error) {
	sums, err := entryRead(archive, SumsFileName)
	if err != nil {
		return nil, err
	}
	return SumsParse(sums)
}

// CoreExtract returns the core coreFileName of archive after checking it
// against the sums file of the archive.
func CoreExtract(archive []byte, coreFileName EntryFileName) ([]byte, error) {
	hashes, err := Sums(archive)
	if err != nil {
		return nil, err
	}
	core, err := entryRead(archive, coreFileName)
	if err != nil {
		return nil, err
	}
	if !SumMatches(hashes, coreFileName, core) {
		return nil, fmt.Errorf("%s: the core archive holds a core that does not match its %s", coreFileName, SumsFileName)
	}
	return core, nil
}
