// Package visor pkg/visor/skychat_hypervisor_serve.go c3-vis-core
package visor

import (
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// skychatHypervisorPath is where a visor serves its skychat to its
// hypervisors, on the dmsg HTTP port beside the log server.
const skychatHypervisorPath = "/skychat/"

// skychatHypervisorHeader marks a response from a visor that serves its
// skychat to its hypervisors. A hypervisor that does not see it is talking
// to an older visor.
const skychatHypervisorHeader = "X-Skywire-Skychat-Hypervisor"

var errSkychatHypervisorForbidden = errors.New("skychat: only a hypervisor of this visor may use its chat")

// skychatHypervisorServe serves skychatHypervisorPath. The caller's key is
// the dmsg or skynet remote address, and only a configured hypervisor
// passes. The request then reaches the local skychat like the local
// hypervisor's proxy does, streamed so the SSE live feed works.
func (v *Visor) skychatHypervisorServe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(skychatHypervisorHeader, "1")
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	var caller cipher.PubKey
	if err := caller.Set(host); err != nil || caller.Null() ||
		!slices.Contains(v.configuredHypervisors(), caller) {
		httputil.WriteJSON(w, r, http.StatusForbidden, errSkychatHypervisorForbidden)
		return
	}
	v.skychatStreamServe(w, r, strings.TrimPrefix(r.URL.Path, skychatHypervisorPath))
}

// skychatStreamServe forwards r to the local skychat and copies the response
// back as it arrives, so a live SSE stream is not buffered. It prefers the
// in-process skychat mux and dials skychat's TCP port only when skychat runs
// as a separate process. r.Context() ends the stream.
func (v *Visor) skychatStreamServe(w http.ResponseWriter, r *http.Request, skychatPath string) {
	// The HTTP servers in front of this carry write deadlines that would cut
	// a long-lived stream, as the SSE handling for /api/log found.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{}) //nolint:errcheck
	if h := launcher.GetHTTPHandler(skyenv.SkychatName); h != nil {
		v.skychatStreamServeInProcess(h, w, r, skychatPath)
		return
	}
	addr := skychatLocalAddr(v)
	if addr == "" {
		http.Error(w, "skychat proxy: addr not configured", http.StatusBadGateway)
		return
	}
	url := "http://" + addr + "/" + strings.TrimPrefix(skychatPath, "/")
	if r.URL.RawQuery != "" {
		url += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, url, r.Body) //nolint:gosec // visor-controlled localhost addr
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	skychatHeadersCopy(req.Header, r.Header)
	req.Header.Set("X-Skychat-Internal-Token", v.skychatInternalToken())

	// No client Timeout, an SSE stream is long-lived and r.Context() ends it.
	resp, err := (&http.Client{}).Do(req) //nolint:gosec // visor-controlled localhost addr
	if err != nil {
		http.Error(w, "skychat proxy: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close() //nolint:errcheck,gosec
	skychatResponseCopy(w, resp)
}

// skychatStreamServeInProcess serves r against the in-process skychat mux.
// Its SSE handler flushes events straight to w, so nothing is buffered.
func (v *Visor) skychatStreamServeInProcess(h http.Handler, w http.ResponseWriter, r *http.Request, skychatPath string) {
	target := "/" + strings.TrimPrefix(skychatPath, "/")
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body) //nolint:gosec // in-process ServeHTTP, no network dial
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	skychatHeadersCopy(req.Header, r.Header)
	req.Header.Set("X-Skychat-Internal-Token", v.skychatInternalToken())
	h.ServeHTTP(w, req)
}

// skychatHeadersCopy copies request headers except the ones net/http
// manages itself.
func skychatHeadersCopy(dst, src http.Header) {
	for k, vv := range src {
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Connection") {
			continue
		}
		for _, h := range vv {
			dst.Add(k, h)
		}
	}
}

// skychatResponseCopy writes resp to w, flushing after every read so SSE
// events reach the browser as they happen.
func skychatResponseCopy(w http.ResponseWriter, resp *http.Response) {
	for k, vv := range resp.Header {
		lk := strings.ToLower(k)
		if lk == "content-length" || lk == "connection" || lk == "transfer-encoding" {
			continue
		}
		for _, h := range vv {
			w.Header().Add(k, h)
		}
	}
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
