// Package chatpage pkg/skychat/chatpage/static.go c4-app-chat
package chatpage

import (
	"net/http"
	"strings"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// StaticFiles serves the ui2 CSS, JS, fonts and htmx under /static/. A
// request naming the file's current content hash in ?v= may be cached for
// good.
func StaticFiles() http.Handler {
	files := http.StripPrefix("/static/", http.FileServerFS(ui2.Static()))
	return httputil.CompressMin(httputil.CompressMinBytes, 5)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := ui2.AssetVersion(strings.TrimPrefix(r.URL.Path, "/static/"))
		if v != "" {
			w.Header().Set("ETag", `W/"`+v+`"`)
		}
		if v != "" && r.URL.Query().Get("v") == v {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
}
