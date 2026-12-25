//go:build js && wasm && !noinstall

package shell

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/0magnet/afero"
	"github.com/0magnet/bottle/proc"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
)

// programInstallDir is where install writes program links, as a Linux
// package manager puts programs in /usr/bin.
const programInstallDir = "/usr/bin"

// programLinkHeadSize is how much of a file is read to find a link.
const programLinkHeadSize = 4096

// programFetchReport is how many bytes pass between progress reports.
const programFetchReport = 4 << 20

// appletsRegisterPlatform adds the applets only a page can run.
func appletsRegisterPlatform() {
	applets["install"] = applet{"install a wasm program from a URL, or a package from its manifest (URL.json): install [-n name] URL [sha256=HEX]; -l lists, --verify checks", runInstall}
	applets["uninstall"] = applet{"remove an installed program or package: uninstall NAME", runUninstall}
}

// programHTTPClient is the client a download of rawURL uses: the embedder's,
// which may honor a proxy, or the browser's fetch.
func (s *Shell) programHTTPClient(rawURL string, env expand.Environ) *http.Client {
	if s.HTTPClient != nil {
		if c := s.HTTPClient(rawURL, env); c != nil {
			return c
		}
	}
	return http.DefaultClient
}

// programFetch downloads rawURL into the program store, checking it is a wasm
// module (gzip or not) and, when want is given, that its sha256 is want. It
// returns the link that names what was stored.
func (s *Shell) programFetch(ctx context.Context, rawURL, want string, env expand.Environ, progress io.Writer) (programLink, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return programLink{}, err
	}
	resp, err := s.programHTTPClient(rawURL, env).Do(req)
	if err != nil {
		return programLink{}, err
	}
	defer resp.Body.Close() //nolint:errcheck // read to the end or abandoned
	if resp.StatusCode != http.StatusOK {
		return programLink{}, fmt.Errorf("%s: %s", rawURL, resp.Status)
	}
	br := bufio.NewReaderSize(resp.Body, 64<<10)
	head, _ := br.Peek(64 << 10) //nolint:errcheck // a short body is checked below
	gz := len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b
	if err := programHeadCheck(head, gz); err != nil {
		return programLink{}, err
	}
	// The bytes are stored before their hash is known, under a key of their
	// own, and moved to the hash once it is.
	fetching := "fetching:" + rawURL
	h := sha256.New()
	counted := &programFetchCounter{w: progress}
	// A gzip download is inflated as it arrives, which measures the module
	// and proves the whole stream sound before anything is linked to it.
	src := io.TeeReader(io.TeeReader(br, h), counted)
	var inflated chan programInflated
	var pw *io.PipeWriter
	if gz {
		var pr *io.PipeReader
		pr, pw = io.Pipe()
		inflated = make(chan programInflated, 1)
		go func() {
			n, err := programInflatedSize(pr)
			_ = pr.CloseWithError(err) //nolint:errcheck // unblocks the writer
			inflated <- programInflated{n: n, err: err}
		}()
		src = io.TeeReader(src, pw)
	}
	n, err := proc.StorePut(fetching, src, gz)
	counted.done()
	wasm := n
	if gz {
		_ = pw.Close() //nolint:errcheck // the end of the stream
		r := <-inflated
		if r.err != nil && (err == nil || errors.Is(err, io.ErrClosedPipe)) {
			err = fmt.Errorf("not a sound gzip stream: %w", r.err)
		}
		wasm = r.n
	}
	if err != nil {
		_ = proc.StoreRemove(fetching) //nolint:errcheck // best effort
		return programLink{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if want != "" && !strings.EqualFold(want, sum) {
		_ = proc.StoreRemove(fetching) //nolint:errcheck // best effort
		return programLink{}, fmt.Errorf("sha256 is %s, want %s", sum, want)
	}
	l := programLink{URL: rawURL, SHA256: sum, Size: n, Wasm: wasm, Gzip: gz}
	if err := proc.StoreRename(fetching, l.programLinkStoreKey()); err != nil {
		return programLink{}, err
	}
	return l, nil
}

// programStoreEnsure fetches l's program into the store when the store does
// not hold it, checking it is the one the link was made for.
func (s *Shell) programStoreEnsure(ctx context.Context, name string, l programLink, hc *interp.HandlerContext) error {
	if ok, err := proc.StoreHas(l.programLinkStoreKey()); err != nil || ok {
		return err
	}
	fmt.Fprintf(hc.Stderr, "fetching %s\n", l.URL) //nolint:errcheck // terminal output
	var progress io.Writer
	if s.IsTerminal != nil && s.IsTerminal(hc.Stderr) {
		progress = hc.Stderr
	}
	got, err := s.programFetch(ctx, l.URL, l.SHA256, hc.Env, progress)
	if err != nil {
		return err
	}
	return programIndexSet(path.Base(name), got)
}

// programInflated is the size of an inflated gzip stream, or why it could
// not be inflated.
type programInflated struct {
	n   int64
	err error
}

// programWasmMax is the largest module install accepts, so a small gzip
// stream cannot inflate into an endless one.
const programWasmMax = 1 << 30

// programInflatedSize reads a gzip stream to its end and returns the size of
// what it inflates to, refusing one larger than programWasmMax.
func programInflatedSize(r io.Reader) (int64, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return 0, err
	}
	n, err := io.CopyN(io.Discard, zr, programWasmMax+1)
	if err == nil {
		return n, fmt.Errorf("it inflates to more than %d bytes", programWasmMax)
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

// programHeadCheck refuses a download that is not a wasm module.
func programHeadCheck(head []byte, gz bool) error {
	if gz {
		zr, err := gzip.NewReader(strings.NewReader(string(head)))
		if err != nil {
			return fmt.Errorf("not a wasm program: %w", err)
		}
		head = make([]byte, 4)
		if _, err := io.ReadFull(zr, head); err != nil {
			return fmt.Errorf("not a wasm program: %w", err)
		}
	}
	if len(head) < 4 || string(head[:4]) != "\x00asm" {
		return errors.New("not a wasm program")
	}
	return nil
}

// programFetchCounter reports progress every programFetchReport bytes.
type programFetchCounter struct {
	w    io.Writer
	n    int64
	next int64
}

func (c *programFetchCounter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	if c.w != nil && c.n >= c.next {
		fmt.Fprintf(c.w, "\r%.1f MB", float64(c.n)/(1<<20)) //nolint:errcheck // progress only
		c.next = c.n + programFetchReport
	}
	return len(p), nil
}

func (c *programFetchCounter) done() {
	if c.w != nil && c.next > 0 {
		fmt.Fprintf(c.w, "\r%.1f MB\n", float64(c.n)/(1<<20)) //nolint:errcheck // progress only
	}
}

// programNameOf is the command name a URL's program installs as: its last
// path element without .gz and .wasm.
func programNameOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	name := path.Base(u.Path)
	name = strings.TrimSuffix(name, ".gz")
	name = strings.TrimSuffix(name, ".wasm")
	if name == "." || name == "/" {
		return ""
	}
	return name
}

// programLinkRead reads the link at name, reporting false when it is not one.
func (s *Shell) programLinkRead(name string) (programLink, bool) {
	f, err := s.FS.Open(name)
	if err != nil {
		return programLink{}, false
	}
	defer f.Close() //nolint:errcheck // read-only
	head := make([]byte, programLinkHeadSize)
	n, _ := io.ReadFull(f, head) //nolint:errcheck // a short file is a short head
	return programLinkParse(head[:n])
}

// installUsage is install's usage line.
const installUsage = "usage: install [-n NAME] [-d DIR] URL [sha256=HEX] | install -l [--verify] | install --verify [NAME...]"

// runInstall is `install [-n NAME] [-d DIR] URL [sha256=HEX]`, `install -l
// [--verify]` and `install --verify [NAME...]`. With -d the module is kept as
// DIR/NAME, such as on a host disk mounted with pty fs, not in the store.
func runInstall(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	var name, dir, rawURL, want string
	var list, verify bool
	var names []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-l":
			list = true
		case a == "--verify":
			verify = true
		case a == "-n" && i+1 < len(args):
			i++
			name = args[i]
		case a == "-d" && i+1 < len(args):
			i++
			dir = args[i]
		case strings.HasPrefix(a, "sha256="):
			want = strings.TrimPrefix(a, "sha256=")
		case verify && !list:
			names = append(names, a)
		case rawURL == "":
			rawURL = a
		default:
			fprintln(hc.Stderr, installUsage)
			return 2
		}
	}
	switch {
	case list:
		return programInstalledList(s, hc, verify)
	case verify:
		return programVerifyNamed(s, hc, append(names, rawURL))
	case rawURL == "":
		fprintln(hc.Stderr, installUsage)
		return 2
	case packageManifestURL(rawURL):
		if name != "" || dir != "" {
			fprintln(hc.Stderr, "install: a package names itself and lives in /usr/lib: no -n or -d")
			return 2
		}
		return s.packageInstall(ctx, hc, rawURL, want)
	}
	if name == "" {
		name = programNameOf(rawURL)
	}
	if name == "" || strings.Contains(name, "/") {
		fprintln(hc.Stderr, "install: give the program a name with -n")
		return 2
	}
	var progress io.Writer
	if s.IsTerminal != nil && s.IsTerminal(hc.Stderr) {
		progress = hc.Stderr
	}
	if dir != "" {
		return s.programInstallToDir(ctx, hc, name, dir, rawURL, want, progress)
	}
	l, err := s.programFetch(ctx, rawURL, want, hc.Env, progress)
	if err != nil {
		return fail(hc, "install", err)
	}
	target := path.Join(programInstallDir, name)
	if old, ok := s.programLinkRead(target); ok && old.SHA256 != l.SHA256 && !s.programStoreKeyUsed(old.programLinkStoreKey(), target) {
		_ = proc.StoreRemove(old.programLinkStoreKey()) //nolint:errcheck // best effort
	}
	if err := s.FS.MkdirAll(programInstallDir, 0o755); err != nil {
		return fail(hc, "install", err)
	}
	if err := afero.WriteFile(s.FS, target, []byte(l.String()), 0o755); err != nil {
		return fail(hc, "install", err)
	}
	if err := programIndexSet(name, l); err != nil {
		return fail(hc, "install", err)
	}
	fmt.Fprintf(hc.Stdout, "installed %s: %.1f MB, sha256 %s\n", target, float64(l.Size)/(1<<20), l.SHA256) //nolint:errcheck // terminal output
	if kept, _ := proc.StorePersist(); !kept {                                                              //nolint:errcheck // reads as not kept
		fmt.Fprintln(hc.Stdout, "the browser has not agreed to keep stored programs: it may clear them, and they are then fetched again") //nolint:errcheck // terminal output
	}
	if !strings.Contains(":"+envGet(hc.Env, "PATH")+":", ":"+programInstallDir+":") {
		fmt.Fprintf(hc.Stdout, "%s is not on PATH: export PATH=$PATH:%s\n", programInstallDir, programInstallDir) //nolint:errcheck // terminal output
	}
	return 0
}

// programIndexSet names l's program as name in the store's index, which a
// store mount shows as a file.
func programIndexSet(name string, l programLink) error {
	return proc.StoreIndexSet(name, &proc.StoreEntry{Key: l.programLinkStoreKey(), URL: l.URL, Size: l.Size, Wasm: l.Wasm})
}

// runUninstall is `uninstall NAME`: the link goes, its name leaves the
// store's index, and the stored program goes with it unless another link
// names it.
func runUninstall(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	if len(args) != 1 || strings.Contains(args[0], "/") {
		fprintln(hc.Stderr, "usage: uninstall NAME")
		return 2
	}
	if code, ok := s.packageUninstall(hc, args[0]); ok {
		return code
	}
	target := path.Join(programInstallDir, args[0])
	l, ok := s.programLinkRead(target)
	if !ok {
		return fail(hc, "uninstall", fmt.Errorf("%s is not installed", args[0]))
	}
	if err := s.FS.Remove(target); err != nil {
		return fail(hc, "uninstall", err)
	}
	if l.Path != "" {
		_ = s.FS.Remove(l.Path) //nolint:errcheck // a file on a disk that is gone stays there
	}
	if err := proc.StoreIndexSet(args[0], nil); err != nil {
		return fail(hc, "uninstall", err)
	}
	if !s.programStoreKeyUsed(l.programLinkStoreKey(), target) {
		if err := proc.StoreRemove(l.programLinkStoreKey()); err != nil {
			return fail(hc, "uninstall", err)
		}
	}
	return 0
}

// programStoreKeyUsed reports whether a link other than except names key.
func (s *Shell) programStoreKeyUsed(key, except string) bool {
	for _, l := range s.programInstalled() {
		if l.path != except && l.link.programLinkStoreKey() == key {
			return true
		}
	}
	return false
}

// programInstalledEntry is one link in programInstallDir.
type programInstalledEntry struct {
	path string
	link programLink
}

func (s *Shell) programInstalled() []programInstalledEntry {
	entries, err := afero.ReadDir(s.FS, programInstallDir)
	if err != nil {
		return nil
	}
	var out []programInstalledEntry
	for _, e := range entries {
		p := path.Join(programInstallDir, e.Name())
		if l, ok := s.programLinkRead(p); ok {
			out = append(out, programInstalledEntry{path: p, link: l})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

// programState is where an installed program's bytes stand: "stored",
// "fetched on next run" when the store has lost them, and with verify
// "verified" or "CORRUPT" by their hash.
func programState(l programLink, verify bool) string {
	key := l.programLinkStoreKey()
	if stored, _ := proc.StoreHas(key); !stored { //nolint:errcheck // reads as not stored
		return "fetched on next run"
	}
	if !verify {
		return "stored"
	}
	r, err := proc.StoreOpen(key)
	if err != nil {
		return "fetched on next run"
	}
	defer r.Close() //nolint:errcheck // read-only
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil || hex.EncodeToString(h.Sum(nil)) != l.SHA256 {
		return "CORRUPT"
	}
	return "verified"
}

// programInstalledList is `install -l [--verify]`: each installed program,
// its size, the state of its bytes, and where it came from. It fails when
// verify finds a program corrupt.
func programInstalledList(s *Shell, hc *interp.HandlerContext, verify bool) int {
	code := 0
	s.packagesList(hc)
	for _, e := range s.programInstalled() {
		state := s.programLinkState(e.link, verify)
		if state == "CORRUPT" {
			code = 1
		}
		if e.link.Package != "" {
			state += ", package " + e.link.Package
		}
		fmt.Fprintf(hc.Stdout, "%-12s %7.1f MB  %-19s %s\n", path.Base(e.path), float64(e.link.Size)/(1<<20), state, e.link.URL) //nolint:errcheck // terminal output
	}
	return code
}

// programVerifyNamed is `install --verify [NAME...]`: each named program's
// stored bytes checked against its link's sha256, every installed one when
// none is named. A corrupt program is dropped from the store, so its next
// run fetches it again.
func programVerifyNamed(s *Shell, hc *interp.HandlerContext, names []string) int {
	var want map[string]bool
	for _, n := range names {
		if n == "" {
			continue
		}
		if want == nil {
			want = map[string]bool{}
		}
		want[n] = true
	}
	code := 0
	for _, e := range s.programInstalled() {
		name := path.Base(e.path)
		if want != nil && !want[name] {
			continue
		}
		delete(want, name)
		state := s.programLinkState(e.link, true)
		if state == "CORRUPT" && e.link.Package != "" {
			code = 1
			state = "CORRUPT, install package " + e.link.Package + " again"
		} else if state == "CORRUPT" && e.link.Path != "" {
			code = 1
			_ = s.FS.Remove(e.link.Path) //nolint:errcheck // fetched again on its next run
			state = "CORRUPT, removed " + e.link.Path
		} else if state == "CORRUPT" {
			code = 1
			_ = proc.StoreRemove(e.link.programLinkStoreKey()) //nolint:errcheck // fetched again on its next run
			state = "CORRUPT, dropped from the store"
		}
		fmt.Fprintf(hc.Stdout, "%s: %s\n", name, state) //nolint:errcheck // terminal output
	}
	for n := range want {
		fmt.Fprintf(hc.Stderr, "install: %s is not installed\n", n) //nolint:errcheck // terminal output
		code = 1
	}
	return code
}

// programFetchToFile downloads rawURL as programFetch does, but writes the
// module, inflated, to file through the shell's filesystem instead of the
// program store, so it can live on a mounted disk. It returns the link.
func (s *Shell) programFetchToFile(ctx context.Context, rawURL, want, file string, env expand.Environ, progress io.Writer) (programLink, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return programLink{}, err
	}
	resp, err := s.programHTTPClient(rawURL, env).Do(req)
	if err != nil {
		return programLink{}, err
	}
	defer resp.Body.Close() //nolint:errcheck // read to the end or abandoned
	if resp.StatusCode != http.StatusOK {
		return programLink{}, fmt.Errorf("%s: %s", rawURL, resp.Status)
	}
	br := bufio.NewReaderSize(resp.Body, 64<<10)
	head, _ := br.Peek(64 << 10) //nolint:errcheck // a short body is checked below
	gz := len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b
	if err := programHeadCheck(head, gz); err != nil {
		return programLink{}, err
	}
	fetched := sha256.New()
	counted := &programFetchCounter{w: progress}
	src := io.TeeReader(io.TeeReader(br, fetched), counted)
	if gz {
		zr, err := gzip.NewReader(src)
		if err != nil {
			return programLink{}, err
		}
		src = io.LimitReader(zr, programWasmMax+1)
	}
	part := path.Join(path.Dir(file), "."+path.Base(file)+".part")
	f, err := s.FS.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return programLink{}, err
	}
	written := sha256.New()
	wasm, err := io.Copy(io.MultiWriter(f, written), src)
	counted.done()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && wasm > programWasmMax {
		err = fmt.Errorf("it inflates to more than %d bytes", programWasmMax)
	}
	sum := hex.EncodeToString(fetched.Sum(nil))
	if err == nil && want != "" && !strings.EqualFold(want, sum) {
		err = fmt.Errorf("sha256 is %s, want %s", sum, want)
	}
	if err != nil {
		_ = s.FS.Remove(part) //nolint:errcheck // best effort
		return programLink{}, err
	}
	if err := s.FS.Rename(part, file); err != nil {
		_ = s.FS.Remove(part) //nolint:errcheck // best effort
		return programLink{}, err
	}
	return programLink{URL: rawURL, SHA256: sum, Size: counted.n, Wasm: wasm, Gzip: gz, Path: file, PathSHA256: hex.EncodeToString(written.Sum(nil))}, nil
}

// programFileState is where a program kept as a file stands: "on disk",
// "missing, fetched on next run" when the file is gone, and with verify
// "on disk, verified" or "CORRUPT" by the file's hash.
func (s *Shell) programFileState(l programLink, verify bool) string {
	f, err := s.FS.Open(l.Path)
	if err != nil {
		return "missing, fetched on next run"
	}
	defer f.Close() //nolint:errcheck // read-only
	if !verify {
		return "on disk"
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != l.PathSHA256 {
		return "CORRUPT"
	}
	return "on disk, verified"
}

// programInstallToDir is install -d: the module goes to dir/name and the link
// names that file.
func (s *Shell) programInstallToDir(ctx context.Context, hc *interp.HandlerContext, name, dir, rawURL, want string, progress io.Writer) int {
	if !path.IsAbs(dir) {
		dir = path.Join(hc.Dir, dir)
	}
	if strings.ContainsAny(dir, " \t\n") {
		return fail(hc, "install", fmt.Errorf("%q: a directory with spaces cannot be named in a link", dir))
	}
	if fi, err := s.FS.Stat(dir); err != nil || !fi.IsDir() {
		return fail(hc, "install", fmt.Errorf("%s is not a directory", dir))
	}
	l, err := s.programFetchToFile(ctx, rawURL, want, path.Join(dir, name), hc.Env, progress)
	if err != nil {
		return fail(hc, "install", err)
	}
	target := path.Join(programInstallDir, name)
	if err := s.FS.MkdirAll(programInstallDir, 0o755); err != nil {
		return fail(hc, "install", err)
	}
	if err := afero.WriteFile(s.FS, target, []byte(l.String()), 0o755); err != nil {
		return fail(hc, "install", err)
	}
	fmt.Fprintf(hc.Stdout, "installed %s: %.1f MB in %s, sha256 %s\n", target, float64(l.Wasm)/(1<<20), l.Path, l.SHA256) //nolint:errcheck // terminal output
	return 0
}

// programLinkState is programState, or programFileState for a program kept
// as a file.
func (s *Shell) programLinkState(l programLink, verify bool) string {
	if l.Path != "" {
		return s.programFileState(l, verify)
	}
	return programState(l, verify)
}
