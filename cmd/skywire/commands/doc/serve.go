// Package doc cmd/skywire/commands/doc/serve.go c4-vis-cli
//
// `skywire doc serve` serves the live cobra tree at / and the embedded prose at /prose/
// as HTML, so docs render in the browser visor with no transport.
package doc

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/0magnet/bottle/vnet"

	skydocs "github.com/skycoin/skywire/docs"
)

var serveAddr string

func init() {
	RootCmd.AddCommand(serveCmd)
	serveCmd.Flags().StringVarP(&serveAddr, "addr", "a", "127.0.0.1:8085", "address to bind to (:8085 serves the whole network)")
}

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Serve the CLI reference and prose docs over HTTP",
	Long: `Serve this binary's own documentation.

The command reference is generated from the live cobra tree on every
request, so it always describes the binary serving it. The prose is the
embedded docs/ markdown. Both are rendered to HTML.

In the browser visor this binds the virtual loopback, so the nested
browser reaches it at /vnet/<port>/ — a same-origin URL it renders
natively, with no visor and no transport needed.

Only this machine can open it. --addr :8085 serves the whole network.

  skywire doc serve                    # 127.0.0.1:8085
  skywire doc serve --addr :8085       # every interface`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		// Use vnet, not net, so under js it binds the page port table the desk opens at
		// /vnet/<port>/.
		ln, err := vnet.Listen("tcp", serveAddr)
		if err != nil {
			return fmt.Errorf("doc serve: listen %s: %w", serveAddr, err)
		}
		cmd.Printf("serving docs on http://%s\n", ln.Addr())
		srv := &http.Server{Handler: docHandler(cmd.Root()), ReadHeaderTimeout: 10 * time.Second}
		if ctx := cmd.Context(); ctx != nil {
			defer context.AfterFunc(ctx, func() { _ = srv.Close() })() //nolint:errcheck
		}
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	},
}

// docHandler builds the site. It walks the cobra tree per request so pages never disagree
// with the binary.
func docHandler(root *cobra.Command) http.Handler {
	mux := http.NewServeMux()

	// Cobra adds the help flag and command to the tree while it is read.
	var treeMx sync.Mutex
	pagesCollect := func() []page {
		treeMx.Lock()
		defer treeMx.Unlock()
		var pages []page
		collect(root, nil, &pages)
		return pages
	}
	pageRender := func(w io.Writer, p page) error {
		treeMx.Lock()
		defer treeMx.Unlock()
		return render(w, p)
	}

	mux.HandleFunc("/prose/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/prose/")
		if name == "" {
			writeHTML(w, r.URL.Path, "prose", proseIndex())
			return
		}
		// Prose links into docs/skywire/ (not embedded) redirect to the generated page. Keep it
		// relative, since the site is served under a base path.
		if rest, ok := strings.CutPrefix(name, "skywire/"); ok {
			// Redirect to the matched command page, never the requested string, so dead links 404 and
			// no request input reaches Location.
			want := strings.Trim(strings.TrimSuffix(strings.Trim(rest, "/"), "README.md"), "/")
			pages := pagesCollect()
			for i := range pages {
				if strings.Join(pages[i].segs, "/") == want {
					// G710 is safe here. relRoot gives only "./" or "../" and the tail is from the cobra tree,
					// so the redirect stays on site.
					http.Redirect(w, r, relRoot(r.URL.Path)+path.Join( //nolint:gosec
						append(append([]string{}, pages[i].segs...), "README.md")...),
						http.StatusFound)
					return
				}
			}
			http.NotFound(w, r)
			return
		}
		// A directory: list it. See proseDirIndex.
		if before, ok := strings.CutSuffix(name, "/"); ok {
			if idx := proseDirIndex(before); idx != nil {
				writeHTML(w, r.URL.Path, name, idx)
				return
			}
			http.NotFound(w, r)
			return
		}
		if siteChrome(name) {
			http.NotFound(w, r)
			return
		}
		b, err := fs.ReadFile(skydocs.Prose(), name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		writeHTML(w, r.URL.Path, name, mdToHTML(b))
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		pages := pagesCollect()

		// URLs use the file layout with README.md, so each command is a directory to the browser
		// and relative links resolve.
		want := strings.Trim(strings.TrimSuffix(strings.Trim(r.URL.Path, "/"), "README.md"), "/")
		for i := range pages {
			if strings.Join(pages[i].segs, "/") == want {
				var md bytes.Buffer
				if err := pageRender(&md, pages[i]); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				writeHTML(w, r.URL.Path, pages[i].title(), mdToHTML(md.Bytes()))
				return
			}
		}
		http.NotFound(w, r)
	})

	return mux
}

// proseTitle returns a doc's first heading, else the file name. It reads only the head of
// the file.
func proseTitle(fsys fs.FS, p string) string {
	f, err := fsys.Open(p)
	if err != nil {
		return path.Base(p)
	}
	defer f.Close() //nolint:errcheck
	sc := bufio.NewScanner(io.LimitReader(f, 8<<10))
	for n := 0; sc.Scan() && n < 40; n++ {
		line := strings.TrimSpace(sc.Text())
		if after, ok := strings.CutPrefix(line, "# "); ok {
			t := strings.TrimSpace(after)
			if t != "" {
				return t
			}
		}
	}
	return path.Base(p)
}

// Section labels for top-level docs. Links still point where the files are, so nothing
// moves.
const (
	secReference = "reference"
	secRFC       = "rfcs and proposals"
	secHistory   = "history"
)

// statusLine matches the status marker these docs open with, such as "Status: draft" or
// "**Retired (...)**", in a quote or not.
var statusLine = regexp.MustCompile(`(?i)^>?\s*\*{0,2}(status|retired)\b`)

// rfcName matches prose whose file name says it is a proposal rather than a
// description of what the code does. Both spellings are in use.
var rfcName = regexp.MustCompile("[-_]rfc[.]md$")

// proseSection picks a top-level doc's section from its status line, with the file name
// as fallback, since names are often wrong.
func proseSection(fsys fs.FS, p string) string {
	f, err := fsys.Open(p)
	if err == nil {
		defer f.Close() //nolint:errcheck
		sc := bufio.NewScanner(io.LimitReader(f, 8<<10))
		for n := 0; sc.Scan() && n < 40; n++ {
			line := strings.TrimSpace(sc.Text())
			if !statusLine.MatchString(line) {
				continue
			}
			l := strings.ToLower(line)
			switch {
			case strings.Contains(l, "retired"), strings.Contains(l, "history"),
				strings.Contains(l, "superseded"):
				return secHistory
			case strings.Contains(l, "proposal"), strings.Contains(l, "proposed"),
				strings.Contains(l, "draft"), strings.Contains(l, "discussion"),
				strings.Contains(l, "design"):
				return secRFC
			case strings.Contains(l, "active"), strings.Contains(l, "landed"),
				strings.Contains(l, "shipped"), strings.Contains(l, "implemented"):
				return secReference
			}
		}
	}
	if rfcName.MatchString(path.Base(p)) {
		return secRFC
	}
	return secReference
}

// proseIndex lists the embedded prose grouped by directory and titled by first heading.
func proseIndex() []byte {
	fsys := skydocs.Prose()
	bySection := map[string][]string{}
	var sections []string
	walkErr := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") || siteChrome(p) {
			return nil
		}
		sec := path.Dir(p)
		if sec == "." {
			// Split the many top-level docs into sections by proseSection, which asks each document
			// and so does not go stale like a curated list.
			sec = proseSection(fsys, p)
		}
		if _, seen := bySection[sec]; !seen {
			sections = append(sections, sec)
		}
		bySection[sec] = append(bySection[sec], p)
		return nil
	})
	// Sort alphabetically, so the status buckets sit among the directory sections.
	slices.Sort(sections)
	var b strings.Builder
	b.WriteString("<h1>prose</h1>")
	for _, sec := range sections {
		names := bySection[sec]
		slices.SortFunc(names, func(a, b string) int {
			return cmp.Compare(strings.ToLower(proseTitle(fsys, a)), strings.ToLower(proseTitle(fsys, b)))
		})
		if sec != "" {
			fmt.Fprintf(&b, "<h2>%s</h2>", html.EscapeString(sec))
		}
		b.WriteString("<ul>")
		for _, n := range names {
			fmt.Fprintf(&b, "<li><a href=%q>%s</a> <small>%s</small></li>",
				n, html.EscapeString(proseTitle(fsys, n)), html.EscapeString(path.Base(n)))
		}
		b.WriteString("</ul>")
	}
	// Say so if the walk fails, or a truncated index would look complete.
	if walkErr != nil {
		fmt.Fprintf(&b, "<p>index incomplete: %s</p>", html.EscapeString(walkErr.Error()))
	}
	return []byte(b.String())
}

// docPage is a constant so the Fprintf fits one line with its nolint directive.
const docPage = `<!doctype html><meta charset=utf-8>
<meta name=viewport content="width=device-width,initial-scale=1">
<title>%s</title><style>
body{max-width:46em;margin:2em auto;padding:0 1em;font:15px/1.6 system-ui,sans-serif;color:#cdd2da;background:#15131c}
a{color:#9d7cff}code{background:#221d2e;padding:.1em .3em;border-radius:3px}
pre{background:#221d2e;padding:1em;overflow-x:auto;border-radius:4px}
pre code{background:none;padding:0}
table{border-collapse:collapse}td,th{border:1px solid #3a3350;padding:.3em .6em}
nav{margin-bottom:2em;font-size:13px}
</style><nav><a href="%[2]s">command reference</a> · <a href="%[2]sprose/">prose</a></nav>
%[3]s`

// relRoot returns the relative path to the site root. Hrefs must be relative because the
// mount prefix (e.g. /<base>/vnet/<port>/) is unknown.
func relRoot(urlPath string) string {
	// A browser resolves relative hrefs against the URL's directory, which is the URL itself
	// only with a trailing slash. path.Dir would get this wrong.
	base := urlPath
	if !strings.HasSuffix(base, "/") {
		base = path.Dir(base)
	}
	if base = strings.Trim(base, "/"); base == "" || base == "." {
		return "./"
	}
	return strings.Repeat("../", strings.Count(base, "/")+1)
}

// writeHTML wraps markdown in a page with no external assets. The title is escaped since
// it can come from the request path.
func writeHTML(w http.ResponseWriter, urlPath, title string, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// A write error means the client hung up, so there is nothing to do.
	fmt.Fprintf(w, docPage, html.EscapeString(title), relRoot(urlPath), body) //nolint:errcheck,gosec
}

// proseDirIndex lists one prose directory, so directory links work as on GitHub. It
// returns nil (404) if there is no prose.
func proseDirIndex(dir string) []byte {
	fsys := skydocs.Prose()
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil
	}
	var files, subdirs []string
	for _, e := range entries {
		switch {
		case e.IsDir():
			subdirs = append(subdirs, e.Name())
		case strings.HasSuffix(e.Name(), ".md"):
			if !siteChrome(path.Join(dir, e.Name())) {
				files = append(files, e.Name())
			}
		}
	}
	if len(files) == 0 && len(subdirs) == 0 {
		return nil
	}
	slices.SortFunc(files, func(a, b string) int {
		return cmp.Compare(strings.ToLower(proseTitle(fsys, path.Join(dir, a))), strings.ToLower(proseTitle(fsys, path.Join(dir, b))))
	})
	slices.Sort(subdirs)
	var b strings.Builder
	fmt.Fprintf(&b, "<h1>%s</h1><ul>", html.EscapeString(dir))
	for _, d := range subdirs {
		fmt.Fprintf(&b, "<li><a href=%q>%s/</a></li>", d+"/", html.EscapeString(d))
	}
	for _, n := range files {
		fmt.Fprintf(&b, "<li><a href=%q>%s</a> <small>%s</small></li>",
			n, html.EscapeString(proseTitle(fsys, path.Join(dir, n))), html.EscapeString(n))
	}
	b.WriteString("</ul>")
	return []byte(b.String())
}

// siteChrome reports markdown that is MkDocs furniture, not prose. index.md uses
// mkdocs-material syntax and routes that cannot resolve here.
func siteChrome(p string) bool { return p == "index.md" }

// SiteChrome is siteChrome for the link check, which lives in the package that
// assembles the command tree.
func SiteChrome(p string) bool { return siteChrome(p) }

// Handler is docHandler for other packages, so the link check can use the real command
// tree, which this package cannot import.
func Handler(root *cobra.Command) http.Handler { return docHandler(root) }
