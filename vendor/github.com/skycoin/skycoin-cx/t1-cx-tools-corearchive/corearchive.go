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
	"path/filepath"
	"sort"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/skycoin/skycoin-cx/t0-cx-core-digest"
)

// CoreName starts the file name of every core, see FileName.
const CoreName = "cx-core"

// SumsFileName is the first entry of an archive and the file beside the
// cores that cx cores builds: one line per core, its BLAKE3-256 in hex, two
// spaces and its file name.
const SumsFileName = "cx-core.sums"

// PlatformFileName is the first entry of an archive, the GOOS and GOARCH of
// its cores as goos/goarch.
const PlatformFileName = "cx-core.platform"

// windowBytes is the zstd window. A core is about 5.5 MB, so the window holds
// the previous cores, and the decoder never keeps more than this in memory.
const windowBytes = 32 << 20

// LibrarySets are the system library sets of the cx build cores, one core
// each, in the order and spelling of CORE_LIBRARY_SETS in the Makefile.
var LibrarySets = [][]string{
	{}, {"file"}, {"net"}, {"osproc"}, {"file", "net"}, {"file", "osproc"}, {"net", "osproc"}, {"file", "net", "osproc"},
	{"cipher"}, {"file", "cipher"}, {"net", "cipher"}, {"osproc", "cipher"}, {"file", "net", "cipher"}, {"file", "osproc", "cipher"}, {"net", "osproc", "cipher"}, {"file", "net", "osproc", "cipher"},
}

// FileName returns the file name of the core that links exactly libraries,
// in number order, for goos: cx-core, then -<library> for each, so
// cx-core-file-net links file and net.
func FileName(libraries []string, goos string) string {
	name := strings.Join(append([]string{CoreName}, libraries...), "-")
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// LibraryTags returns the go build tags that select libraries in
// t6-cx-command-core, cxcorelibrary<library> for each.
func LibraryTags(libraries []string) []string {
	tags := make([]string, 0, len(libraries))
	for _, library := range libraries {
		tags = append(tags, "cxcorelibrary"+library)
	}
	return tags
}

// SumsFormat returns the sums file of cores, a map of file name to file.
func SumsFormat(cores map[string][]byte) []byte {
	names := make([]string, 0, len(cores))
	for name := range cores {
		names = append(names, name)
	}
	sort.Strings(names)
	var sums bytes.Buffer
	for _, name := range names {
		hash := digest.CxHashOfBytes(cores[name])
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(hash[:]), name)
	}
	return sums.Bytes()
}

// SumsParse returns the hash in hex of each file name of a sums file.
func SumsParse(sums []byte) (map[string]string, error) {
	hashes := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(sums), "\n"), "\n") {
		hash, name, found := strings.Cut(line, "  ")
		if !found || len(hash) != 2*digest.CxHashSize || name == "" {
			return nil, fmt.Errorf("%s: bad line %q", SumsFileName, line)
		}
		hashes[name] = hash
	}
	return hashes, nil
}

// SumMatches reports whether core is the file name of hashes.
func SumMatches(hashes map[string]string, name string, core []byte) bool {
	hash := digest.CxHashOfBytes(core)
	return hashes[name] != "" && hashes[name] == hex.EncodeToString(hash[:])
}

// Write writes the archive of the cores of directory for goos and goarch,
// every core of LibrarySets, to w. The same cores always give the same
// archive.
func Write(w io.Writer, directory string, goos string, goarch string) error {
	cores := map[string][]byte{}
	var names []string
	for _, libraries := range LibrarySets {
		name := FileName(libraries, goos)
		core, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			return err
		}
		cores[name] = core
		names = append(names, name)
	}
	encoder, err := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithWindowSize(windowBytes), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	archive := tar.NewWriter(encoder)
	entryWrite := func(name string, mode int64, content []byte) error {
		header := &tar.Header{Name: name, Mode: mode, Size: int64(len(content)), Format: tar.FormatUSTAR}
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		_, err := archive.Write(content)
		return err
	}
	if err := entryWrite(PlatformFileName, 0o644, []byte(goos+"/"+goarch+"\n")); err != nil {
		return err
	}
	if err := entryWrite(SumsFileName, 0o644, SumsFormat(cores)); err != nil {
		return err
	}
	for _, name := range names {
		if err := entryWrite(name, 0o755, cores[name]); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return encoder.Close()
}

// errEntryMissing is the error of CoreExtract for a name the archive lacks.
var errEntryMissing = errors.New("not in the core archive")

// entryRead returns the entry name of archive, reading the stream only up to
// it.
func entryRead(archive []byte, name string) ([]byte, error) {
	decoder, err := zstd.NewReader(bytes.NewReader(archive), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(windowBytes))
	if err != nil {
		return nil, err
	}
	defer decoder.Close()
	entries := tar.NewReader(decoder)
	for {
		header, err := entries.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s: %w", name, errEntryMissing)
		}
		if err != nil {
			return nil, fmt.Errorf("core archive: %w", err)
		}
		if header.Name == name {
			return io.ReadAll(entries)
		}
	}
}

// Platform returns the goos/goarch of the cores of archive.
func Platform(archive []byte) (string, error) {
	platform, err := entryRead(archive, PlatformFileName)
	return strings.TrimSuffix(string(platform), "\n"), err
}

// Sums returns the hashes of the sums file of archive.
func Sums(archive []byte) (map[string]string, error) {
	sums, err := entryRead(archive, SumsFileName)
	if err != nil {
		return nil, err
	}
	return SumsParse(sums)
}

// CoreExtract returns the core name of archive after checking it against the
// sums file of the archive.
func CoreExtract(archive []byte, name string) ([]byte, error) {
	hashes, err := Sums(archive)
	if err != nil {
		return nil, err
	}
	core, err := entryRead(archive, name)
	if err != nil {
		return nil, err
	}
	if !SumMatches(hashes, name, core) {
		return nil, fmt.Errorf("%s: the core archive holds a core that does not match its %s", name, SumsFileName)
	}
	return core, nil
}
