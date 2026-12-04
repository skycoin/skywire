//go:build js && wasm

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
	"path"
	"sort"
	"strings"

	"github.com/0magnet/afero"
	"github.com/0magnet/bottle/proc"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
)

// programInstallDir is where install writes program links.
const programInstallDir = "/usr/local/bin"

// programLinkHeadSize is how much of a file is read to find a link.
const programLinkHeadSize = 4096

// programFetchReport is how many bytes pass between progress reports.
const programFetchReport = 4 << 20

// appletsRegisterPlatform adds the applets only a page can run.
func appletsRegisterPlatform() {
	applets["install"] = applet{"install a wasm program from a URL: install [-n name] URL [sha256=HEX]; -l lists", runInstall}
	applets["uninstall"] = applet{"remove an installed program: uninstall NAME", runUninstall}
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
	n, err := proc.StorePut(fetching, io.TeeReader(io.TeeReader(br, h), counted), gz)
	counted.done()
	if err != nil {
		_ = proc.StoreRemove(fetching) //nolint:errcheck // best effort
		return programLink{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if want != "" && !strings.EqualFold(want, sum) {
		_ = proc.StoreRemove(fetching) //nolint:errcheck // best effort
		return programLink{}, fmt.Errorf("sha256 is %s, want %s", sum, want)
	}
	l := programLink{URL: rawURL, SHA256: sum, Size: n, Gzip: gz}
	if err := proc.StoreRename(fetching, l.programLinkStoreKey()); err != nil {
		return programLink{}, err
	}
	return l, nil
}

// programStoreEnsure fetches l's program into the store when the store does
// not hold it, checking it is the one the link was made for.
func (s *Shell) programStoreEnsure(ctx context.Context, l programLink, hc *interp.HandlerContext) error {
	if ok, err := proc.StoreHas(l.programLinkStoreKey()); err != nil || ok {
		return err
	}
	fmt.Fprintf(hc.Stderr, "fetching %s\n", l.URL) //nolint:errcheck // terminal output
	var progress io.Writer
	if s.IsTerminal != nil && s.IsTerminal(hc.Stderr) {
		progress = hc.Stderr
	}
	_, err := s.programFetch(ctx, l.URL, l.SHA256, hc.Env, progress)
	return err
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

// runInstall is `install [-n NAME] URL [sha256=HEX]` and `install -l`.
func runInstall(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	var name, rawURL, want string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-l":
			return programInstalledList(s, hc)
		case a == "-n" && i+1 < len(args):
			i++
			name = args[i]
		case strings.HasPrefix(a, "sha256="):
			want = strings.TrimPrefix(a, "sha256=")
		case rawURL == "":
			rawURL = a
		default:
			fprintln(hc.Stderr, "usage: install [-n NAME] URL [sha256=HEX] | install -l")
			return 2
		}
	}
	if rawURL == "" {
		fprintln(hc.Stderr, "usage: install [-n NAME] URL [sha256=HEX] | install -l")
		return 2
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
	fmt.Fprintf(hc.Stdout, "installed %s: %.1f MB, sha256 %s\n", target, float64(l.Size)/(1<<20), l.SHA256) //nolint:errcheck // terminal output
	if !strings.Contains(":"+envGet(hc.Env, "PATH")+":", ":"+programInstallDir+":") {
		fmt.Fprintf(hc.Stdout, "%s is not on PATH: export PATH=$PATH:%s\n", programInstallDir, programInstallDir) //nolint:errcheck // terminal output
	}
	return 0
}

// runUninstall is `uninstall NAME`: the link goes, and the stored program
// with it unless another link names it.
func runUninstall(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	if len(args) != 1 || strings.Contains(args[0], "/") {
		fprintln(hc.Stderr, "usage: uninstall NAME")
		return 2
	}
	target := path.Join(programInstallDir, args[0])
	l, ok := s.programLinkRead(target)
	if !ok {
		return fail(hc, "uninstall", fmt.Errorf("%s is not installed", args[0]))
	}
	if err := s.FS.Remove(target); err != nil {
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

// programInstalledList is `install -l`: each installed program, its size,
// whether its bytes are in the store, and where it came from.
func programInstalledList(s *Shell, hc *interp.HandlerContext) int {
	for _, e := range s.programInstalled() {
		stored, _ := proc.StoreHas(e.link.programLinkStoreKey()) //nolint:errcheck // reads as not stored
		state := "stored"
		if !stored {
			state = "fetched on next run"
		}
		fmt.Fprintf(hc.Stdout, "%-12s %7.1f MB  %-19s %s\n", path.Base(e.path), float64(e.link.Size)/(1<<20), state, e.link.URL) //nolint:errcheck // terminal output
	}
	return 0
}
