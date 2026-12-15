//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_ui2_chat.go c3-vis-core
package visor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/skychat/chatpage"
)

// The chat tab is the skychat page of pkg/skychat/chatpage, the same one the
// skychat app serves on its own address. Direct messages go through the
// visor's skychat app, rooms through the group RPCs. Calls play only on the
// hypervisor's own visor.

// ui2ChatState is the chat page, made on first use.
type ui2ChatState struct {
	once sync.Once
	page chatpage.Server
}

// ui2ChatHost is the hypervisor as the chat page's Host.
type ui2ChatHost struct{ hv *Hypervisor }

func (h ui2ChatHost) PageContext(r *http.Request) context.Context { return h.hv.ui2Ctx(r) }

func (h ui2ChatHost) SkychatCall(visorPK, method, path, query string, body any) ([]byte, int, error) {
	return h.hv.ui2SkychatCall(visorPK, method, path, query, body)
}

func (hv *Hypervisor) ui2ChatPage() *chatpage.Server {
	hv.chat.once.Do(func() { hv.chat.page.Host = ui2ChatHost{hv} })
	return &hv.chat.page
}

// ui2ChatServe is the chatpage method that serves a group of routes.
type ui2ChatServe func(*chatpage.Server) func(http.ResponseWriter, *http.Request, string, chatpage.Target)

func (hv *Hypervisor) ui2ChatRoutes(r *httputil.Router) {
	add := func(routes []chatpage.Route, serve ui2ChatServe, voice bool) {
		for _, rt := range routes {
			if rt.Method == http.MethodPost {
				r.Post("/visors/{pk}/"+rt.Path, hv.ui2Chat(rt.Op, serve, voice))
				continue
			}
			r.Get("/visors/{pk}/"+rt.Path, hv.ui2Chat(rt.Op, serve, voice))
		}
	}
	add(chatpage.Routes, func(s *chatpage.Server) func(http.ResponseWriter, *http.Request, string, chatpage.Target) {
		return s.Serve
	}, false)
	add(chatpage.PeerRoutes, func(s *chatpage.Server) func(http.ResponseWriter, *http.Request, string, chatpage.Target) {
		return s.Peers
	}, false)
	add(chatpage.VoiceRoutes, func(s *chatpage.Server) func(http.ResponseWriter, *http.Request, string, chatpage.Target) {
		return s.Voice
	}, true)
}

// ui2Chat serves one chat page action for the visor in the path. The voice
// strip, when voice is set, shows its own off state.
func (hv *Hypervisor) ui2Chat(op string, serve ui2ChatServe, voice bool) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		pk := r.PathValue("pk")
		local := pk == hv.c.PK.Hex()
		t := chatpage.Target{PK: pk, Visor: ctx.API, Voice: local && hv.visor != nil}
		if local && hv.visor == nil && !voice {
			hv.ui2ChatPage().Unavailable(w, r, pk, errSkychatProxyNoLocal.Error())
			return
		}
		serve(hv.ui2ChatPage())(w, r, op, t)
	})
}

// ui2SkychatCall runs one request against the skychat app of the visor
// visorPK, the local one in process and a remote one over dmsg.
func (hv *Hypervisor) ui2SkychatCall(visorPK, method, path, query string, body any) ([]byte, int, error) {
	var rd *bytes.Reader
	hdr := http.Header{}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rd = bytes.NewReader(b)
		hdr.Set("Content-Type", "application/json")
	} else {
		rd = bytes.NewReader(nil)
	}
	var (
		code int
		out  []byte
		err  error
	)
	switch {
	case visorPK != hv.c.PK.Hex():
		code, out, err = hv.skychatRemoteCall(visorPK, method, path, query, hdr, rd)
	case hv.visor == nil:
		return nil, 0, errSkychatProxyNoLocal
	default:
		code, _, out, err = hv.visor.SkychatProxy(method, path, query, hdr, rd)
	}
	if err == nil && code/100 != 2 {
		err = errors.New(strings.TrimSpace(string(out)))
		if len(out) == 0 {
			err = errors.New(http.StatusText(code))
		}
	}
	return out, code, err
}
