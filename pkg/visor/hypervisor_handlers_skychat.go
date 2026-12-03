// Package visor pkg/visor/hypervisor_handlers_skychat.go c3-vis-core
//
// Hypervisor HTTP routes for skychat: password get/set/clear and a
// reverse proxy to a visor's skychat HTTP server. The proxy is
// what backs the hvui's "Chat" tab — the browser talks to the
// hypervisor (already authenticated), the hypervisor adds the
// internal-token header and forwards to localhost:<skychat-port>.
// A managed remote visor's skychat is reached over dmsg, see
// skychat_hypervisor_serve.go for the visor side.
package visor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/usermanager"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	errSkychatProxyNoLocal   = errors.New("skychat proxy: no local visor")
	errSkychatProxyNoDmsg    = errors.New("skychat proxy: this hypervisor has no dmsg client to reach a remote visor")
	errSkychatProxyUnmanaged = errors.New("skychat proxy: the chat of a visor is only available through a hypervisor it is connected to")
	errSkychatProxyRemoteOld = errors.New("skychat proxy: this visor runs a version that does not serve its chat to its hypervisor, update it to use the Chat tab here")
)

// skychatRemoteDialTimeout and skychatRemoteHeaderTimeout bound a request to
// a remote visor's skychat until its response headers arrive, so an
// unreachable or old visor gives an error instead of a hang.
const (
	skychatRemoteDialTimeout   = 30 * time.Second
	skychatRemoteHeaderTimeout = 30 * time.Second
)

// skychatRemoteBodyMax bounds a buffered answer from a remote visor's skychat.
const skychatRemoteBodyMax = 32 << 20

// skychatRemoteRequestHeaders are the browser headers passed on to a remote
// visor's skychat. The hypervisor session cookie and credentials stay here.
var skychatRemoteRequestHeaders = []string{"Accept", "Content-Type", "Last-Event-ID"}

func (hv *Hypervisor) getSkychatPassword() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		set, err := ctx.API.SkychatPasswordIsSet()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		addr, _ := ctx.API.SkychatLocalAddr() //nolint:errcheck // best effort
		httputil.WriteJSON(w, r, http.StatusOK, struct {
			Set       bool   `json:"set"`
			LocalAddr string `json:"local_addr,omitempty"`
		}{Set: set, LocalAddr: addr})
	})
}

func (hv *Hypervisor) putSkychatPassword() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var rb struct {
			OldPassword string `json:"old_password"`
			NewPassword string `json:"new_password"`
		}
		if err := httputil.ReadJSON(r, &rb); err != nil {
			if err != io.EOF {
				hv.log(r).Warnf("putSkychatPassword: %v", err)
			}
			httputil.WriteJSON(w, r, http.StatusBadRequest, usermanager.ErrMalformedRequest)
			return
		}
		if err := ctx.API.SetSkychatPassword(rb.OldPassword, rb.NewPassword); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, true)
	})
}

func (hv *Hypervisor) deleteSkychatPassword() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		// Accept the old password from either a JSON body or a
		// query string — Angular's HttpClient DELETE doesn't
		// naturally carry a body, so the hvui sends ?old_password=.
		var rb struct {
			OldPassword string `json:"old_password"`
		}
		_ = httputil.ReadJSON(r, &rb) //nolint:errcheck
		if rb.OldPassword == "" {
			rb.OldPassword = r.URL.Query().Get("old_password")
		}
		if err := ctx.API.ClearSkychatPassword(rb.OldPassword); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, true)
	})
}

// skychatProxyHandler forwards every request under
// /api/visors/<pk>/skychat/proxy/* to that visor's skychat. The local
// visor's skychat is served in process, or over its localhost port. A
// connected remote visor's skychat is reached over dmsg on its HTTP port,
// where the visor lets only its configured hypervisors through.
func (hv *Hypervisor) skychatProxyHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pk, err := pkFromParam(r)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		path := r.URL.Path
		idx := strings.Index(path, "/skychat/proxy/")
		if idx < 0 {
			http.Error(w, "bad skychat proxy URL", http.StatusBadRequest)
			return
		}
		skychatPath := strings.TrimPrefix(path[idx+len("/skychat/proxy"):], "/")

		if pk != hv.c.PK {
			if _, ok := hv.visorConn(pk); !ok {
				httputil.WriteJSON(w, r, http.StatusNotFound, errSkychatProxyUnmanaged)
				return
			}
			hv.skychatRemoteForward(w, r, pk, skychatPath)
			return
		}
		if hv.visor == nil {
			httputil.WriteJSON(w, r, http.StatusNotImplemented, errSkychatProxyNoLocal)
			return
		}

		// SSE / event streams are infinite — the buffered SkychatProxy (io.ReadAll
		// + 30s client timeout) blocks forever on them, which is why the DM live
		// stream showed "Disconnected". Proxy those with flushing instead.
		base := skychatPath
		if i := strings.IndexByte(base, '?'); i >= 0 {
			base = base[:i]
		}
		if base == "sse" || base == "events" || strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
			hv.visor.skychatStreamServe(w, r, skychatPath)
			return
		}

		status, hdr, body, err := hv.visor.SkychatProxy(r.Method, skychatPath, r.URL.RawQuery, r.Header, r.Body)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadGateway, err)
			return
		}
		for k, vv := range hdr {
			lk := strings.ToLower(k)
			if lk == "content-length" || lk == "connection" || lk == "transfer-encoding" {
				continue
			}
			for _, h := range vv {
				w.Header().Add(k, h)
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write(body) //nolint:errcheck,gosec
	}
}

// skychatRemoteForward sends r to the skychat of the remote visor pk over
// dmsg and streams the answer back, so its SSE live feed works as the
// local one does. A visor without the route gets errSkychatProxyRemoteOld.
func (hv *Hypervisor) skychatRemoteForward(w http.ResponseWriter, r *http.Request, pk cipher.PubKey, skychatPath string) {
	resp, err := hv.skychatRemoteDo(r.Context(), pk.Hex(), r.Method, skychatPath, r.URL.RawQuery, r.Header, r.Body)
	switch {
	case errors.Is(err, errSkychatProxyRemoteOld):
		httputil.WriteJSON(w, r, http.StatusNotImplemented, err)
		return
	case err != nil:
		httputil.WriteJSON(w, r, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close() //nolint:errcheck

	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{}) //nolint:errcheck
	skychatResponseCopy(w, resp)
}

// skychatRemoteCall is one buffered request to the remote visor's skychat,
// for callers that render the answer themselves, such as the ui2 chat tab.
func (hv *Hypervisor) skychatRemoteCall(visorPK, method, skychatPath, query string, hdr http.Header, body io.Reader) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), skychatRemoteDialTimeout+skychatRemoteHeaderTimeout)
	defer cancel()
	resp, err := hv.skychatRemoteDo(ctx, visorPK, method, skychatPath, query, hdr, body)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	out, err := io.ReadAll(io.LimitReader(resp.Body, skychatRemoteBodyMax))
	return resp.StatusCode, out, err
}

// skychatRemoteDo sends one request to the skychat of the visor visorPK on
// its dmsg HTTP port. Only the headers in skychatRemoteRequestHeaders go
// along. A visor that predates the route gives errSkychatProxyRemoteOld.
func (hv *Hypervisor) skychatRemoteDo(ctx context.Context, visorPK, method, skychatPath, query string, hdr http.Header, body io.Reader) (*http.Response, error) {
	url := fmt.Sprintf("http://%s:%d%s%s", visorPK, visorconfig.DmsgHTTPPort, skychatHypervisorPath, strings.TrimPrefix(skychatPath, "/"))
	if query != "" {
		url += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body) //nolint:gosec // host is a connected visor's key, dialed over dmsg
	if err != nil {
		return nil, err
	}
	for _, k := range skychatRemoteRequestHeaders {
		for _, v := range hdr.Values(k) {
			req.Header.Add(k, v)
		}
	}
	resp, err := hv.skychatRemoteRoundTripper().RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("skychat proxy: cannot reach visor %s: %w", visorPK, err)
	}
	if resp.Header.Get(skychatHypervisorHeader) == "" {
		_ = resp.Body.Close() //nolint:errcheck
		return nil, errSkychatProxyRemoteOld
	}
	resp.Header.Del(skychatHypervisorHeader)
	return resp, nil
}

// skychatRemoteRoundTripper returns the transport that carries
// skychatRemoteForward over dmsg. It is a plain http.Transport, so canceling
// the browser request also closes a live stream.
func (hv *Hypervisor) skychatRemoteRoundTripper() http.RoundTripper {
	hv.skychatRemoteOnce.Do(func() {
		if hv.skychatRemoteTransport != nil {
			return
		}
		hv.skychatRemoteTransport = &http.Transport{
			DialContext:           hv.skychatRemoteDial,
			DisableCompression:    true,
			ResponseHeaderTimeout: skychatRemoteHeaderTimeout,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConnsPerHost:   2,
		}
	})
	return hv.skychatRemoteTransport
}

// skychatRemoteDial opens a dmsg stream to the HTTP port of the visor whose
// key is the host of addr.
func (hv *Hypervisor) skychatRemoteDial(ctx context.Context, _, addr string) (net.Conn, error) {
	if hv.dmsgC == nil {
		return nil, errSkychatProxyNoDmsg
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var pk cipher.PubKey
	if err := pk.Set(host); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, skychatRemoteDialTimeout)
	defer cancel()
	return hv.dmsgC.Dial(ctx, dmsg.Addr{PK: pk, Port: visorconfig.DmsgHTTPPort})
}
