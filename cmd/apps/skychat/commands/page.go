// Package commands cmd/apps/skychat/commands/page.go c4-app-chat
//
// The web page: the same ui2 chat page the hypervisor's Chat tab shows
// (pkg/skychat/chatpage), served at visors/<pk>/chat. Its calls to the
// skychat API run in process, and the hypervisor paths the page script uses
// (api/visors/<pk>/skychat/proxy/, api/csrf) are served here too, so one
// page works in both places.
package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/skycoin/skywire/pkg/skychat/chatpage"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

var (
	pageServer  = &chatpage.Server{Host: pageHost{}}
	pageCatalog = sync.OnceValue(func() *ui2.Catalog { return ui2.NewCatalog(ui2.Translations()) })

	// pageMuxMu guards pageMux, the API mux the page calls in process.
	pageMuxMu sync.RWMutex
	pageMux   http.Handler
)

type pageCallKey struct{}

// pageCall is whether r is the page's own in-process call to the API. The
// page request it serves already passed the password gate.
func pageCall(r *http.Request) bool { return r.Context().Value(pageCallKey{}) != nil }

// pageHost is skychat as the chat page's Host.
type pageHost struct{}

func (pageHost) PageContext(r *http.Request) context.Context {
	p := ui2.Page{Base: ui2.BaseFor(r.URL.Path), Skychat: true, Embed: chatpage.EmbedRequested(r)}
	if pairEnable {
		p.CallPK = pagePK()
	}
	var lang string
	if c, err := r.Cookie(ui2.LangCookie); err == nil {
		lang = c.Value
	}
	p.Lang = ui2.PickLang(lang, r.Header.Get("Accept-Language"))
	return ui2.With(r.Context(), p, pageCatalog())
}

var errPageNoMux = errors.New("skychat: the API is not up yet")

// SkychatCall runs the request against this app's own API mux. The visor
// key is this app's and is not needed.
func (pageHost) SkychatCall(_, method, path, query string, body any) ([]byte, int, error) {
	pageMuxMu.RLock()
	mux := pageMux
	pageMuxMu.RUnlock()
	if mux == nil {
		return nil, 0, errPageNoMux
	}
	var rd bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rd.Reset(b)
	}
	target := "/" + strings.TrimPrefix(path, "/")
	if query != "" {
		target += "?" + query
	}
	ctx := context.WithValue(context.Background(), pageCallKey{}, true)
	req := httptest.NewRequestWithContext(ctx, method, target, &rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	out := w.Body.Bytes()
	var err error
	if w.Code/100 != 2 {
		err = errors.New(strings.TrimSpace(string(out)))
		if len(out) == 0 {
			err = errors.New(http.StatusText(w.Code))
		}
	}
	return out, w.Code, err
}

// pagePK is the key the page is served under: the visor's, the CXO
// identity's, or "local" for a standalone app with neither.
func pagePK() string {
	if appCl != nil {
		return appCl.Config().VisorPK.Hex()
	}
	if pk := cxoIdentityPK(); !pk.Null() {
		return pk.Hex()
	}
	if tcpListen != "" || len(tcpPeers) > 0 {
		if pk, _, _, err := resolveTCPIdentity(); err == nil {
			return pk.Hex()
		}
	}
	return "local"
}

// pageTarget is the chat the page opens: through the visor when there is
// one, else on this app alone.
func pageTarget(r *http.Request) chatpage.Target {
	t := chatpage.Target{PK: r.PathValue("pk")}
	if api := pairRPCGet(); api != nil {
		t.Visor, t.Voice = api, true
		return t
	}
	t.Visor = visorless{}
	return t
}

// registerPageHandlers serves the page, its static files and the hypervisor
// paths its script calls, on mux.
func registerPageHandlers(mux *http.ServeMux) {
	pageMuxMu.Lock()
	pageMux = mux
	pageMuxMu.Unlock()
	add := func(rt chatpage.Route, serve func(http.ResponseWriter, *http.Request, string, chatpage.Target)) {
		mux.HandleFunc(rt.Method+" /visors/{pk}/"+rt.Path, requireAuthFunc(func(w http.ResponseWriter, r *http.Request) {
			serve(w, r, rt.Op, pageTarget(r))
		}))
	}
	for _, rt := range chatpage.Routes {
		add(rt, pageServer.Serve)
	}
	for _, rt := range chatpage.PeerRoutes {
		add(rt, pageServer.Peers)
	}
	for _, rt := range chatpage.VoiceRoutes {
		add(rt, pageServer.Voice)
	}
	mux.Handle("GET /static/", chatpage.StaticFiles())
	mux.HandleFunc("GET /api/csrf", func(w http.ResponseWriter, _ *http.Request) {
		// The API takes no token: the page and the API share this origin.
		writeJSON(w, map[string]string{"csrf_token": ""})
	})
	mux.Handle("/api/visors/{pk}/skychat/proxy/{rest...}", requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + r.PathValue("rest")
		r2.URL.RawPath = ""
		mux.ServeHTTP(w, r2)
	})))
	mux.Handle("GET /{$}", requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc := ui2.VisorURL(pagePK(), "chat")
		if r.URL.RawQuery != "" {
			loc += "?" + r.URL.RawQuery
		}
		w.Header().Set("Location", loc)
		w.WriteHeader(http.StatusSeeOther)
	})))
}
