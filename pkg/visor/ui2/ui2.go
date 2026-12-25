// Package ui2 pkg/visor/ui2/ui2.go c3-vis-core
//
// Package ui2 is a server rendered hypervisor UI built with templ and htmx.
// It only renders. The hypervisor handlers fetch the data from the visor API
// and hand it here, so the package carries no visor dependency.
//
// Never use html/template or text/template here: they panic under TinyGo.
package ui2

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"strings"
)

//go:generate go run github.com/a-h/templ/cmd/templ@v0.3.1070 generate

// HTMXVersion is the vendored static/htmx.min.js, checked against the npm
// tarball integrity of htmx.org@2.0.11.
const HTMXVersion = "2.0.11"

//go:embed static
var static embed.FS

var staticFS = func() fs.FS {
	sub, err := fs.Sub(static, "static")
	if err != nil {
		panic(err)
	}
	return sub
}()

// assetVer maps each static file to a short hash of its content, so a page
// can name a URL that changes whenever the file does.
var assetVer = func() map[string]string {
	m := map[string]string{}
	_ = fs.WalkDir(staticFS, ".", func(p string, d fs.DirEntry, err error) error { //nolint:errcheck
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(staticFS, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		m[p] = hex.EncodeToString(sum[:6])
		return nil
	})
	return m
}()

// Static is every file the pages load (CSS, JS, htmx, fonts and the icon),
// rooted at static/.
func Static() fs.FS { return staticFS }

// AssetVersion is the content hash of a static file, or "" if there is none.
func AssetVersion(name string) string { return assetVer[name] }

// Asset is the URL of a static file, relative to the page's <base>, carrying
// its content hash so it can be cached for good.
func Asset(name string) string {
	return "static/" + name + "?v=" + assetVer[name]
}

// TourText is the dashboard tour's text in lang, hv-tour.<lang>.md, else the
// English hv-tour.md.
func TourText(lang string) string {
	if name := "hv-tour." + lang + ".md"; assetVer[name] != "" {
		return name
	}
	return "hv-tour.md"
}

// BaseFor is the relative path from the request path back to the root. Every
// URL in a page is relative to it, so pages keep working under the
// /vnet/<port>/ prefix the in-tab visor's service worker adds.
func BaseFor(path string) string {
	n := strings.Count(path, "/") - 1
	if n <= 0 {
		return "./"
	}
	return strings.Repeat("../", n)
}

// Page is what every page and fragment needs to render: where the root is,
// the language, and whether there is a session to log out of.
type Page struct {
	Base   string
	Lang   string
	Auth   bool
	HVPK   string
	Remote bool
	TPViz  bool
	// Embed drops the top bar and the page frame for a page framed by the
	// desk (?embed=1). The page shows them again when it is not framed.
	Embed bool
	// Wasm is whether the hypervisor runs in a browser tab, which has no
	// host for the host-only tabs.
	Wasm bool
	// Files is whether this build has the Files tab.
	Files bool
	// Refresh is how often, in seconds, the visor list polls.
	Refresh int
	// Skychat is the chat page the skychat app serves on its own address,
	// with no hypervisor menus or visor tabs around it.
	Skychat bool
	// CallPK is the visor whose incoming calls ring on every page, "" for none.
	CallPK string
	cat    *Catalog
}

type pageKey struct{}

// With returns ctx carrying p, rendering with the catalog c.
func With(ctx context.Context, p Page, c *Catalog) context.Context {
	p.cat = c
	return context.WithValue(ctx, pageKey{}, &p)
}

// From is the Page in ctx, or an English page rooted at "./".
func From(ctx context.Context) *Page {
	if p, ok := ctx.Value(pageKey{}).(*Page); ok {
		return p
	}
	return &Page{Base: "./", Lang: "en"}
}

// T translates key into the page language. args are name, value pairs that
// fill {{ name }} placeholders, as ngx-translate does.
func T(ctx context.Context, key string, args ...string) string {
	p := From(ctx)
	s := p.cat.Get(p.Lang, key)
	for i := 0; i+1 < len(args); i += 2 {
		s = strings.ReplaceAll(s, "{{ "+args[i]+" }}", args[i+1])
		s = strings.ReplaceAll(s, "{{"+args[i]+"}}", args[i+1])
	}
	return s
}

// Failed is msg after the translated lead-in of an error, so error text from
// the API, which stays English, still reads as an error in the page language.
func Failed(ctx context.Context, msg string) string {
	const key = "ui2.errors.failed"
	if msg == "" {
		return ""
	}
	if s := T(ctx, key, "error", msg); s != key {
		return s
	}
	return msg
}

func toastText(ctx context.Context, msg string, failed bool) string {
	if failed {
		return Failed(ctx, msg)
	}
	return msg
}
