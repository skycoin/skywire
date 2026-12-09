// Package visor pkg/visor/model_key.go c3-vis-core
//
// The model key service: a serve entry with model_key_file set answers only
// POST /v1/messages and forwards it to the model provider with the key read
// from that file, so a whitelisted visor (a browser desk) can use a model
// without ever holding the key. The key is never logged, and neither are
// request headers or bodies.
package visor

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// modelKeyUpstreamDefault is the provider the service forwards to, the Anthropic
// Messages API (https://docs.anthropic.com/en/api/messages).
const modelKeyUpstreamDefault = "https://api.anthropic.com"

// modelKeyBodyLimit caps a request body. A request with many images is the
// largest a caller is expected to send.
var modelKeyBodyLimit int64 = 32 << 20

const (
	modelKeyPath = "/v1/messages"
	// modelKeyAPIVersion is sent when the caller sends none
	// (https://docs.anthropic.com/en/api/versioning).
	modelKeyAPIVersion = "2023-06-01"
)

// errModelKeyNoWhitelist refuses a model key entry open to every peer.
var errModelKeyNoWhitelist = errors.New("a model key service needs a whitelist, so that only the listed visors can use the key")

// modelKeyRead reads the key from path, refusing a file that other users can
// read. Errors name the path only.
func modelKeyRead(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("model key file %s: %w", path, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("model key file %s is readable by other users; chmod 600 it", path)
	}
	b, err := os.ReadFile(path) //nolint:gosec // the operator's own key file
	if err != nil {
		return "", fmt.Errorf("model key file %s: %w", path, err)
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("model key file %s is empty", path)
	}
	return key, nil
}

// modelKeyHandler forwards POST /v1/messages to upstream with the key from
// keyFile in place of any the caller sent, streaming the reply as it comes.
func modelKeyHandler(log logging.FieldLogger, upstream *url.URL, keyFile string, caller string) http.Handler {
	logged := func(r *http.Request, status int) {
		log.WithField("method", r.Method).WithField("path", r.URL.Path).
			WithField("status", status).WithField("caller", caller).Info("model key request")
	}
	proxy := func(key string) *httputil.ReverseProxy {
		return &httputil.ReverseProxy{
			Rewrite: func(r *httputil.ProxyRequest) {
				r.SetURL(upstream)
				r.Out.URL.Path = modelKeyPath
				r.Out.URL.RawPath = ""
				r.Out.Host = upstream.Host
				for _, h := range []string{"Authorization", "Cookie", "X-Skywire-Remote-PK", "X-Skywire-Transport"} {
					r.Out.Header.Del(h)
				}
				r.Out.Header.Set("X-Api-Key", key)
				if r.Out.Header.Get("Anthropic-Version") == "" {
					r.Out.Header.Set("Anthropic-Version", modelKeyAPIVersion)
				}
			},
			FlushInterval: -1,
			ModifyResponse: func(resp *http.Response) error {
				logged(resp.Request, resp.StatusCode)
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				status := http.StatusBadGateway
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					status = http.StatusRequestEntityTooLarge
				}
				logged(r, status)
				http.Error(w, http.StatusText(status), status)
			},
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || strings.TrimSuffix(r.URL.Path, "/") != modelKeyPath {
			logged(r, http.StatusNotFound)
			http.Error(w, "only POST "+modelKeyPath, http.StatusNotFound)
			return
		}
		key, err := modelKeyRead(keyFile)
		if err != nil {
			log.WithError(err).Warn("model key unavailable")
			logged(r, http.StatusServiceUnavailable)
			http.Error(w, "model key unavailable on this visor", http.StatusServiceUnavailable)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, modelKeyBodyLimit)
		proxy(key).ServeHTTP(w, r)
	})
}

// serveModelKey serves one caller of a model key entry.
func (v *Visor) serveModelKey(conn net.Conn, keyFile string, pk cipher.PubKey, havePK bool) {
	raw := modelKeyUpstreamDefault
	if v.modelKeyUpstream != "" {
		raw = v.modelKeyUpstream
	}
	upstream, err := url.Parse(raw)
	if err != nil {
		v.log.WithError(err).Error("model key upstream")
		return
	}
	caller := "unknown"
	if havePK {
		caller = pk.Hex()
	}
	lis := newSingleConnListener(conn)
	srv := &http.Server{
		ErrorLog:          logging.NewStdLogger(v.log),
		Handler:           modelKeyHandler(v.log.WithField("_module", "model_key"), upstream, keyFile, caller),
		ReadHeaderTimeout: 30 * time.Second,
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateClosed || s == http.StateHijacked {
				_ = lis.Close() //nolint:errcheck
			}
		},
	}
	_ = srv.Serve(lis) //nolint:errcheck
}
