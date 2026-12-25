//go:build js && wasm && !noinstall

package shell

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/0magnet/afero"
	"github.com/0magnet/bottle/proc"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
)

// programInstallDirOld is where links were made before they moved to
// /usr/bin. A page that still has them there has them moved once.
const programInstallDirOld = "/usr/local/bin"

// packageManifestMax is the largest manifest install reads.
const packageManifestMax = 16 << 20

// packageTarMax is the largest tar a package may inflate to.
const packageTarMax = 4 << 30

// packagesMu keeps one package operation at a time: an install, an
// uninstall, or the mount of a tree a program is about to run from.
var packagesMu sync.Mutex

var packagesSetupOnce sync.Once

// platformSetup, once per page, moves links left in /usr/local/bin to
// /usr/bin and mounts the trees of the packages installed before the page
// loaded. It runs on its own goroutine, as a shell may be made inside a JS
// callback, where waiting on the store would hold the page; a program run
// before it is done mounts its own package first.
func (s *Shell) platformSetup() {
	packagesSetupOnce.Do(func() {
		go func() {
			packagesMu.Lock()
			defer packagesMu.Unlock()
			s.programLinksMove()
			for _, rec := range s.packageRecords() {
				if ok, _ := proc.StoreHas(rec.Key); ok { //nolint:errcheck // reads as not stored
					_ = s.packageMount(rec) //nolint:errcheck // mounted again when one of its programs runs
				}
			}
		}()
	})
}

// programLinksMove moves the links install made in /usr/local/bin to
// /usr/bin, where it makes them now, keeping one already there.
func (s *Shell) programLinksMove() {
	entries, err := afero.ReadDir(s.FS, programInstallDirOld)
	if err != nil {
		return
	}
	for _, e := range entries {
		old := path.Join(programInstallDirOld, e.Name())
		l, ok := s.programLinkRead(old)
		if !ok {
			continue
		}
		target := path.Join(programInstallDir, e.Name())
		if _, err := s.FS.Stat(target); err != nil {
			if s.FS.MkdirAll(programInstallDir, 0o755) != nil || afero.WriteFile(s.FS, target, []byte(l.String()), 0o755) != nil {
				continue
			}
		}
		_ = s.FS.Remove(old) //nolint:errcheck // best effort
	}
}

// packageRecordPath is where name's record is kept.
func packageRecordPath(name string) string { return path.Join(packageRecordDir, name+".json") }

// packageRecordRead reads name's record, reporting false when name is not
// an installed package.
func (s *Shell) packageRecordRead(name string) (*packageRecord, bool) {
	b, err := afero.ReadFile(s.FS, packageRecordPath(name))
	if err != nil {
		return nil, false
	}
	rec := &packageRecord{}
	if err := json.Unmarshal(b, rec); err != nil || rec.Name != name {
		return nil, false
	}
	return rec, true
}

// packageRecords returns every installed package's record.
func (s *Shell) packageRecords() []*packageRecord {
	entries, err := afero.ReadDir(s.FS, packageRecordDir)
	if err != nil {
		return nil
	}
	var out []*packageRecord
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			if rec, ok := s.packageRecordRead(name); ok {
				out = append(out, rec)
			}
		}
	}
	return out
}

// packageMount shows rec's tree at its root from the store.
func (s *Shell) packageMount(rec *packageRecord) error {
	tree, err := json.Marshal(rec.Tree)
	if err != nil {
		return err
	}
	// The directory is made in the filesystem under the mount, so its
	// parent lists it.
	if err := s.FS.MkdirAll(rec.Root, 0o755); err != nil {
		return err
	}
	return proc.StoreTreeMount(rec.Root, rec.Key, string(tree))
}

// packageEnsure makes name's tree ready to run a program from: mounted, and
// fetched again first when the store has lost it.
func (s *Shell) packageEnsure(ctx context.Context, name string, hc *interp.HandlerContext) error {
	packagesMu.Lock()
	rec, ok := s.packageRecordRead(name)
	if !ok {
		packagesMu.Unlock()
		return fmt.Errorf("package %s is not installed", name)
	}
	if s.packageMounted(rec) {
		packagesMu.Unlock()
		return nil
	}
	stored, _ := proc.StoreHas(rec.Key) //nolint:errcheck // reads as not stored
	if stored {
		err := s.packageMount(rec)
		packagesMu.Unlock()
		return err
	}
	packagesMu.Unlock()
	fmt.Fprintf(hc.Stderr, "package %s left the browser store, fetching %s\n", name, rec.URL) //nolint:errcheck // terminal output
	if code := s.packageInstall(ctx, hc, rec.URL, ""); code != 0 {
		return fmt.Errorf("package %s could not be fetched again", name)
	}
	return nil
}

// packageMounted reports whether rec's tree is the one at its root: one of
// its files is there at its size.
func (s *Shell) packageMounted(rec *packageRecord) bool {
	for _, e := range rec.Tree {
		if e.Type == "f" {
			fi, err := s.FS.Stat(path.Join(rec.Root, e.Path))
			return err == nil && fi.Size() == e.Size
		}
	}
	return false
}

// packageFetchArchive downloads a package's archive into the store under
// fetching, checking it as it arrives, and reads its tar. It returns the
// tar's contents, the archive's sha256 and its size.
func (s *Shell) packageFetchArchive(ctx context.Context, m *packageManifest, archiveURL, fetching string, env expand.Environ, progress io.Writer) (*packageTar, string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return nil, "", 0, err
	}
	resp, err := s.programHTTPClient(archiveURL, env).Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close() //nolint:errcheck // read to the end or abandoned
	if resp.StatusCode != http.StatusOK {
		return nil, "", 0, fmt.Errorf("%s: %s", archiveURL, resp.Status)
	}
	h := sha256.New()
	counted := &programFetchCounter{w: progress}
	fetched := io.TeeReader(io.TeeReader(bufio.NewReaderSize(resp.Body, 64<<10), h), counted)
	zr, err := gzip.NewReader(fetched)
	if err != nil {
		return nil, "", 0, fmt.Errorf("%s is not a tar.gz: %w", archiveURL, err)
	}
	// The tar goes into the store as it inflates, while its headers are read
	// for the tree.
	pr, pw := io.Pipe()
	type stored struct {
		n   int64
		err error
	}
	done := make(chan stored, 1)
	go func() {
		n, err := proc.StorePut(fetching, pr, false)
		_ = pr.CloseWithError(err) //nolint:errcheck // unblocks the reader of the tar
		done <- stored{n, err}
	}()
	t, err := packageTarRead(io.TeeReader(io.LimitReader(zr, packageTarMax+1), pw), m.Name, m.Programs)
	if err == nil && t.TarLength > packageTarMax {
		err = fmt.Errorf("%s inflates to more than %d bytes", archiveURL, int64(packageTarMax))
	}
	if err == nil {
		_, err = io.Copy(io.Discard, fetched) // the rest of the download, for its hash
	}
	pw.CloseWithError(err) //nolint:errcheck,gosec // ends the store's read
	st := <-done
	counted.done()
	if err == nil {
		err = st.err
	}
	if err != nil {
		_ = proc.StoreRemove(fetching) //nolint:errcheck // best effort
		return nil, "", 0, err
	}
	return t, hex.EncodeToString(h.Sum(nil)), counted.n, nil
}

// packageInstall is install of a package by its manifest's URL. want, when
// given, is the sha256 the archive must have.
func (s *Shell) packageInstall(ctx context.Context, hc *interp.HandlerContext, manifestURL, want string) int {
	var progress io.Writer
	if s.IsTerminal != nil && s.IsTerminal(hc.Stderr) {
		progress = hc.Stderr
	}
	m, err := s.packageManifestFetch(ctx, manifestURL, hc.Env)
	if err != nil {
		return fail(hc, "install", err)
	}
	if want != "" && !strings.EqualFold(want, m.SHA256) {
		return fail(hc, "install", fmt.Errorf("manifest names sha256 %s, want %s", m.SHA256, want))
	}
	base, err := url.Parse(manifestURL)
	if err != nil {
		return fail(hc, "install", err)
	}
	ref, err := url.Parse(m.Archive)
	if err != nil {
		return fail(hc, "install", err)
	}
	archiveURL := base.ResolveReference(ref).String()
	fmt.Fprintf(hc.Stderr, "fetching %s %s\n", m.Name, archiveURL) //nolint:errcheck // terminal output
	fetching := "fetching:" + archiveURL
	t, sum, size, err := s.packageFetchArchive(ctx, m, archiveURL, fetching, hc.Env, progress)
	if err != nil {
		return fail(hc, "install", err)
	}
	if !strings.EqualFold(sum, m.SHA256) {
		_ = proc.StoreRemove(fetching) //nolint:errcheck // best effort
		return fail(hc, "install", fmt.Errorf("%s: sha256 is %s, the manifest says %s", archiveURL, sum, m.SHA256))
	}
	if missing := packageMissing(m, t); len(missing) > 0 {
		_ = proc.StoreRemove(fetching) //nolint:errcheck // best effort
		return fail(hc, "install", fmt.Errorf("the archive lacks %d files its manifest names, the first %s", len(missing), missing[0]))
	}
	key := packageStoreKey(sum)
	if err := proc.StoreRename(fetching, key); err != nil {
		return fail(hc, "install", err)
	}

	packagesMu.Lock()
	defer packagesMu.Unlock()
	if old, ok := s.packageRecordRead(m.Name); ok {
		s.packageRemove(old, old.Key != key)
	}
	rec := &packageRecord{
		Name: m.Name, Version: m.Version, URL: manifestURL, Archive: archiveURL,
		SHA256: sum, Size: size, Key: key, Root: "/" + packageRoot(m.Name),
		Tree: t.Entries, Programs: m.Programs,
	}
	files := make([]string, 0, len(t.Files))
	for p := range t.Files {
		files = append(files, p)
	}
	sort.Strings(files)
	for _, p := range files {
		abs := "/" + p
		if err := s.FS.MkdirAll(path.Dir(abs), 0o755); err != nil {
			return fail(hc, "install", err)
		}
		if err := afero.WriteFile(s.FS, abs, t.Files[p], 0o644); err != nil {
			return fail(hc, "install", err)
		}
		rec.Files = append(rec.Files, abs)
	}
	if err := s.packageMount(rec); err != nil {
		return fail(hc, "install", err)
	}
	if err := s.FS.MkdirAll(programInstallDir, 0o755); err != nil {
		return fail(hc, "install", err)
	}
	names := make([]string, 0, len(m.Programs))
	for cmd := range m.Programs {
		names = append(names, cmd)
	}
	sort.Strings(names)
	for _, cmd := range names {
		p := packagePathClean(m.Programs[cmd])
		var wasm int64
		for _, e := range t.Entries {
			if "/"+packageRoot(m.Name)+"/"+e.Path == "/"+p {
				wasm = e.Size
			}
		}
		target := path.Join(programInstallDir, cmd)
		if old, ok := s.programLinkRead(target); ok && old.Package == "" && !s.programStoreKeyUsed(old.programLinkStoreKey(), target) {
			_ = proc.StoreRemove(old.programLinkStoreKey()) //nolint:errcheck // best effort
			_ = proc.StoreIndexSet(cmd, nil)                //nolint:errcheck // best effort
		}
		l := programLink{URL: manifestURL, SHA256: sum, Size: size, Wasm: wasm, Gzip: true, Path: "/" + p, PathSHA256: t.Sums[p], Package: m.Name}
		if err := afero.WriteFile(s.FS, target, []byte(l.String()), 0o755); err != nil {
			return fail(hc, "install", err)
		}
		rec.Links = append(rec.Links, target)
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return fail(hc, "install", err)
	}
	if err := s.FS.MkdirAll(packageRecordDir, 0o755); err != nil {
		return fail(hc, "install", err)
	}
	if err := afero.WriteFile(s.FS, packageRecordPath(m.Name), b, 0o644); err != nil {
		return fail(hc, "install", err)
	}
	treeFiles := 0
	for _, e := range t.Entries {
		if e.Type == "f" {
			treeFiles++
		}
	}
	fmt.Fprintf(hc.Stdout, "installed %s %s: %.1f MB, %d files in %s, programs %s, sha256 %s\n", //nolint:errcheck // terminal output
		m.Name, m.Version, float64(size)/(1<<20), treeFiles, rec.Root, strings.Join(names, " "), sum)
	if kept, _ := proc.StorePersist(); !kept { //nolint:errcheck // reads as not kept
		fmt.Fprintln(hc.Stdout, "the browser has not agreed to keep stored programs: it may clear them, and they are then fetched again") //nolint:errcheck // terminal output
	}
	return 0
}

// packageManifestFetch downloads and checks a package's manifest.
func (s *Shell) packageManifestFetch(ctx context.Context, rawURL string, env expand.Environ) (*packageManifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.programHTTPClient(rawURL, env).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", rawURL, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, packageManifestMax+1))
	if err != nil {
		return nil, err
	}
	if len(b) > packageManifestMax {
		return nil, fmt.Errorf("%s: a manifest over %d bytes", rawURL, packageManifestMax)
	}
	m := &packageManifest{}
	if err := json.Unmarshal(b, m); err != nil {
		return nil, fmt.Errorf("%s is not a package manifest: %w", rawURL, err)
	}
	if err := packageManifestCheck(m); err != nil {
		return nil, err
	}
	return m, nil
}

// packageRemove takes rec's package away: its links, its files, its mount
// and its record, and with dropStore its tar from the store.
func (s *Shell) packageRemove(rec *packageRecord, dropStore bool) {
	for _, l := range rec.Links {
		if cur, ok := s.programLinkRead(l); ok && cur.Package == rec.Name {
			_ = s.FS.Remove(l) //nolint:errcheck // best effort
		}
	}
	for _, f := range rec.Files {
		_ = s.FS.Remove(f) //nolint:errcheck // best effort
	}
	_ = proc.StoreTreeUnmount(rec.Root)          //nolint:errcheck // best effort
	_ = s.FS.Remove(rec.Root)                    //nolint:errcheck // the empty directory under the mount
	_ = s.FS.Remove(packageRecordPath(rec.Name)) //nolint:errcheck // best effort
	if dropStore {
		_ = proc.StoreRemove(rec.Key) //nolint:errcheck // best effort
	}
}

// packageUninstall is uninstall of a package. It reports false when name is
// no package, and refuses a program that belongs to one.
func (s *Shell) packageUninstall(hc *interp.HandlerContext, name string) (int, bool) {
	packagesMu.Lock()
	defer packagesMu.Unlock()
	rec, ok := s.packageRecordRead(name)
	if !ok {
		if l, ok := s.programLinkRead(path.Join(programInstallDir, name)); ok && l.Package != "" {
			return fail(hc, "uninstall", fmt.Errorf("%s belongs to package %s: uninstall %s", name, l.Package, l.Package)), true
		}
		return 0, false
	}
	s.packageRemove(rec, true)
	fmt.Fprintf(hc.Stdout, "removed %s %s: %d links, %d files, %s\n", rec.Name, rec.Version, len(rec.Links), len(rec.Files), rec.Root) //nolint:errcheck // terminal output
	return 0, true
}

// packagesList is the packages part of install -l.
func (s *Shell) packagesList(hc *interp.HandlerContext) {
	for _, rec := range s.packageRecords() {
		state := "stored"
		if ok, _ := proc.StoreHas(rec.Key); !ok { //nolint:errcheck // reads as not stored
			state = "fetched on next run"
		}
		progs := make([]string, 0, len(rec.Programs))
		for cmd := range rec.Programs {
			progs = append(progs, cmd)
		}
		sort.Strings(progs)
		fmt.Fprintf(hc.Stdout, "%-12s %7.1f MB  %-19s package %s %s in %s: %s\n", rec.Name, float64(rec.Size)/(1<<20), state, rec.Name, rec.Version, rec.Root, strings.Join(progs, " ")) //nolint:errcheck // terminal output
	}
}

// packageManifestURL reports whether rawURL names a package manifest.
func packageManifestURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && strings.HasSuffix(u.Path, ".json")
}

// packageRecordDir holds one record per installed package, as pacman keeps
// /var/lib/pacman/local.
const packageRecordDir = "/var/lib/websh/packages"

// packageRecord is an installed package as /var/lib/websh/packages/NAME.json
// keeps it: where it came from, its store key, where its tree is mounted, the
// tree, the files written and the links made, so uninstall removes all of it
// and a reload mounts the tree again.
type packageRecord struct {
	Name     string             `json:"name"`
	Version  string             `json:"version"`
	URL      string             `json:"url"`
	Archive  string             `json:"archive"`
	SHA256   string             `json:"sha256"`
	Size     int64              `json:"size"`
	Key      string             `json:"key"`
	Root     string             `json:"root"`
	Tree     []packageTreeEntry `json:"tree"`
	Files    []string           `json:"files"`
	Links    []string           `json:"links"`
	Programs map[string]string  `json:"programs"`
}

// packageStoreKey is the program store key of a package's tar.
func packageStoreKey(sum string) string { return "pkg:sha256:" + sum }
