//go:build !noinstall

package shell

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// A package is a tar.gz laid out as a Linux package is: its tree under
// usr/lib/NAME, small files such as a license under usr/share, and its
// programs named in the manifest beside it. Install keeps the tree in the
// program store and mounts it at /usr/lib/NAME, writes the other files, and
// links each program into /usr/bin.

// packageSmallFileMax is the largest file outside the tree a package may
// carry: those are written into the filesystem, which a page snapshots.
const packageSmallFileMax = 1 << 20

// packageManifest describes a package: its name and version, its archive
// (a URL relative to the manifest's), the archive's sha256 and size, its
// programs (command name -> path in the archive) and every file in it.
type packageManifest struct {
	Name     string            `json:"name"`
	Version  string            `json:"version"`
	Archive  string            `json:"archive"`
	SHA256   string            `json:"sha256"`
	Size     int64             `json:"size"`
	Programs map[string]string `json:"programs"`
	Files    []string          `json:"files"`
}

// packageManifestCheck refuses a manifest install could not act on safely.
func packageManifestCheck(m *packageManifest) error {
	if m.Name == "" || strings.ContainsAny(m.Name, "/ \t\n") || m.Name == "." || m.Name == ".." {
		return fmt.Errorf("package name %q is not a name", m.Name)
	}
	if b, err := hex.DecodeString(m.SHA256); err != nil || len(b) != sha256.Size {
		return fmt.Errorf("package %s: sha256 %q is not a sha256", m.Name, m.SHA256)
	}
	if m.Archive == "" {
		return fmt.Errorf("package %s names no archive", m.Name)
	}
	if len(m.Programs) == 0 {
		return fmt.Errorf("package %s has no programs", m.Name)
	}
	root := packageRoot(m.Name)
	for cmd, p := range m.Programs {
		if cmd == "" || strings.Contains(cmd, "/") {
			return fmt.Errorf("package %s: program name %q is not a name", m.Name, cmd)
		}
		if !strings.HasPrefix(packagePathClean(p), root+"/") {
			return fmt.Errorf("package %s: program %s is %s, outside %s", m.Name, cmd, p, root)
		}
	}
	return nil
}

// packageRoot is where a package's tree lives in the archive, usr/lib/NAME.
func packageRoot(name string) string { return "usr/lib/" + name }

// packagePathClean is an archive member's path relative to the archive's
// root, or "" for one that climbs out of it.
func packagePathClean(p string) string {
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return ""
		}
	}
	return strings.TrimPrefix(path.Clean("/"+p), "/")
}

// packageTreeEntry is a member of a package's tree as bottle's
// proc.storeTreeMount takes it: its path in the tree, type ("f", "d" or
// "l"), mode, size, offset of its bytes in the tar, a link's target, and
// whether it is a wasm program.
type packageTreeEntry struct {
	Path    string `json:"p"`
	Type    string `json:"t"`
	Mode    uint32 `json:"m"`
	Size    int64  `json:"s,omitempty"`
	Offset  int64  `json:"o,omitempty"`
	Target  string `json:"l,omitempty"`
	Program bool   `json:"x,omitempty"`
	MtimeMs int64  `json:"mt,omitempty"`
}

// packageTar is what reading a package's tar found: the tree's entries, the
// other small files with their bytes, the sha256 of each program, and every
// member's path.
type packageTar struct {
	Entries   []packageTreeEntry
	Files     map[string][]byte
	Sums      map[string]string
	Members   map[string]bool
	TarLength int64
}

// packageCounter counts the bytes read through it.
type packageCounter struct {
	r io.Reader
	n int64
}

func (c *packageCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// packageTarRead reads a package's uncompressed tar from r to its end. A tar
// reader reads a header and stops at the bytes it describes, so what has been
// read when Next returns is the offset of the member's bytes in the tar.
func packageTarRead(r io.Reader, name string, programs map[string]string) (*packageTar, error) {
	root := packageRoot(name)
	isProgram := map[string]bool{}
	for _, p := range programs {
		isProgram[packagePathClean(p)] = true
	}
	out := &packageTar{Files: map[string][]byte{}, Sums: map[string]string{}, Members: map[string]bool{}}
	counted := &packageCounter{r: r}
	tr := tar.NewReader(counted)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		p := packagePathClean(h.Name)
		if p == "" {
			if h.Typeflag == tar.TypeDir {
				continue // the archive's own root
			}
			return nil, fmt.Errorf("archive member %q is outside the archive", h.Name)
		}
		out.Members[p] = true
		inTree := p == root || strings.HasPrefix(p, root+"/")
		if !inTree {
			switch {
			case h.Typeflag == tar.TypeDir, h.Typeflag == tar.TypeSymlink && strings.HasPrefix(p, "usr/bin/"):
				continue // usr/bin is made of program links
			case h.Typeflag != tar.TypeReg:
				return nil, fmt.Errorf("archive member %s is outside %s and not a file", p, root)
			case h.Size > packageSmallFileMax:
				return nil, fmt.Errorf("archive member %s is outside %s and over %d bytes", p, root, packageSmallFileMax)
			}
			b, err := io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
			out.Files[p] = b
			continue
		}
		e := packageTreeEntry{Path: strings.TrimPrefix(strings.TrimPrefix(p, root), "/"), Mode: uint32(h.FileInfo().Mode().Perm()), MtimeMs: h.ModTime.UnixMilli()}
		switch h.Typeflag {
		case tar.TypeDir:
			e.Type = "d"
		case tar.TypeSymlink:
			e.Type, e.Target = "l", h.Linkname
		case tar.TypeReg:
			e.Type, e.Size, e.Offset = "f", h.Size, counted.n
			sum := sha256.New()
			head := &bytes.Buffer{}
			if _, err := io.Copy(io.MultiWriter(sum, &packageHead{b: head}), tr); err != nil { //nolint:gosec // G110: the caller caps the inflated stream

				return nil, err
			}
			e.Program = e.Mode&0o111 != 0 && bytes.HasPrefix(head.Bytes(), []byte("\x00asm"))
			if isProgram[p] {
				if !e.Program {
					return nil, fmt.Errorf("program %s is not a wasm program with its execute bit set", p)
				}
				out.Sums[p] = hex.EncodeToString(sum.Sum(nil))
			}
		default:
			return nil, fmt.Errorf("archive member %s has a type install does not keep (%c)", p, h.Typeflag)
		}
		if e.Path != "" {
			out.Entries = append(out.Entries, e)
		}
	}
	// The end of the archive and any padding after it.
	if _, err := io.Copy(io.Discard, counted); err != nil {
		return nil, err
	}
	out.TarLength = counted.n
	sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Path < out.Entries[j].Path })
	return out, nil
}

// packageHead keeps the first bytes written to it.
type packageHead struct{ b *bytes.Buffer }

func (h *packageHead) Write(p []byte) (int, error) {
	if room := 4 - h.b.Len(); room > 0 {
		h.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// packageMissing returns the manifest's files the archive does not hold.
func packageMissing(m *packageManifest, t *packageTar) []string {
	var missing []string
	for _, f := range m.Files {
		if p := packagePathClean(f); p != "" && !t.Members[p] {
			missing = append(missing, f)
		}
	}
	return missing
}
