// Package visor pkg/visor/hypervisor_handlers_disc_proxy.go c3-vis-core
// dmsg-discovery proxy. Visors connected to the embedded dmsg server are answered locally
// so they can reach each other when public discovery is down.
package visor

import (
	"encoding/json"
	"fmt"
	"net/http"
	gohttputil "net/http/httputil"
	"net/url"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/httputil"
)

// localEntryFor synthesizes a client entry for a pk with an active session, else nil.
// It lists only the embedded server as delegated.
func (hv *Hypervisor) localEntryFor(pk cipher.PubKey) *dmsgdisc.Entry {
	if hv.lanDmsg == nil || hv.lanDmsg.Server == nil {
		return nil
	}
	sessions := hv.lanDmsg.Server.GetSessions()
	if _, ok := sessions[pk]; !ok {
		return nil
	}
	return &dmsgdisc.Entry{
		Static: pk,
		Client: &dmsgdisc.Client{
			DelegatedServers: []cipher.PubKey{hv.lanDmsg.PK},
		},
	}
}

// upstreamDiscProxy returns a reverse proxy to the upstream dmsg-discovery, or nil when
// no URL is configured.
func (hv *Hypervisor) upstreamDiscProxy() *gohttputil.ReverseProxy {
	if hv.c.DmsgDiscovery == "" {
		return nil
	}
	target, err := url.Parse(hv.c.DmsgDiscovery)
	if err != nil {
		hv.logger.WithError(err).WithField("url", hv.c.DmsgDiscovery).
			Warn("Could not parse upstream dmsg-discovery URL; proxy fall-through disabled")
		return nil
	}
	rp := gohttputil.NewSingleHostReverseProxy(target)
	// Paths already start with "/dmsg-discovery/", so no rewriting is needed.
	return rp
}

// discProxyEntryGet answers entry lookups locally for sessioned PKs, else from upstream.
func (hv *Hypervisor) discProxyEntryGet(upstream *gohttputil.ReverseProxy) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pkStr := r.PathValue("pk")
		var pk cipher.PubKey
		if err := pk.Set(pkStr); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": "invalid public key"})
			return
		}

		if entry := hv.localEntryFor(pk); entry != nil {
			httputil.WriteJSON(w, r, http.StatusOK, entry)
			return
		}

		if upstream == nil {
			httputil.WriteJSON(w, r, http.StatusNotFound, map[string]string{"error": "entry not found locally and no upstream configured"})
			return
		}
		upstream.ServeHTTP(w, r)
	}
}

// discProxyForward forwards requests to upstream discovery unmodified, for entry writes
// and server lists.
func (hv *Hypervisor) discProxyForward(upstream *gohttputil.ReverseProxy) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if upstream == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, map[string]string{"error": "upstream dmsg-discovery not configured"})
			return
		}
		upstream.ServeHTTP(w, r)
	}
}

// discLocalEntryGet returns the local view of `pk`, never falling
// through to upstream. 404 when not locally known.
func (hv *Hypervisor) discLocalEntryGet() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pkStr := r.PathValue("pk")
		var pk cipher.PubKey
		if err := pk.Set(pkStr); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": "invalid public key"})
			return
		}
		entry := hv.localEntryFor(pk)
		if entry == nil {
			httputil.WriteJSON(w, r, http.StatusNotFound, map[string]string{"error": "entry not in local registry"})
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, entry)
	}
}

// discLocalAll returns entries for every PK sessioned with the embedded dmsg server.
func (hv *Hypervisor) discLocalAll() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries := []*dmsgdisc.Entry{}
		if hv.lanDmsg != nil && hv.lanDmsg.Server != nil {
			for pk := range hv.lanDmsg.Server.GetSessions() {
				entries = append(entries, &dmsgdisc.Entry{
					Static: pk,
					Client: &dmsgdisc.Client{
						DelegatedServers: []cipher.PubKey{hv.lanDmsg.PK},
					},
				})
			}
		}
		httputil.WriteJSON(w, r, http.StatusOK, entries)
	}
}

// localPKsJSONHandler returns only the locally connected PKs, for tooling.
func (hv *Hypervisor) localPKsJSONHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pks := []string{}
		if hv.lanDmsg != nil && hv.lanDmsg.Server != nil {
			for pk := range hv.lanDmsg.Server.GetSessions() {
				pks = append(pks, pk.String())
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pks) //nolint:errcheck
	}
}

// discoveryURLForVisor returns the URL visors should use as dmsg-discovery here. It is
// empty when HTTPAddr is loopback or unspecified.
func (hv *Hypervisor) discoveryURLForVisor() string {
	addr := hv.c.HTTPAddr
	if addr == "" {
		return ""
	}
	hostPart := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		hostPart = addr[:i]
	}
	if hostPart == "" || hostPart == "127.0.0.1" || hostPart == "localhost" || hostPart == "0.0.0.0" || hostPart == "::" {
		return ""
	}
	scheme := "http"
	if hv.c.EnableTLS {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, addr)
}
