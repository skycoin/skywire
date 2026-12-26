// Package visor pkg/visor/hypervisor_handlers_misc.go c3-vis-core
package visor

import (
	"context"
	"net/http"
	"strings"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/usermanager"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func (hv *Hypervisor) getPong() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte(`"PONG!"`)); err != nil {
			hv.log(r).WithError(err).Warn("getPong: Failed to send PONG!")
		}
	}
}

func (hv *Hypervisor) getCsrf() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.useCsrf() {
			token, err := newCSRFToken()
			if err != nil {
				httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
				return
			}

			httputil.WriteJSON(w, r, http.StatusOK, Csrf{
				Token: token,
			})
		} else {
			httputil.WriteJSON(w, r, http.StatusOK, Csrf{Token: ""})
		}
	}
}

func (hv *Hypervisor) getAbout() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dmsgConnected := false
		dmsgSessions := 0
		if hv.dmsgC != nil {
			sessions := hv.dmsgC.AllSessions()
			dmsgSessions = len(sessions)
			dmsgConnected = dmsgSessions > 0
		}
		httputil.WriteJSON(w, r, http.StatusOK, About{
			PubKey:        hv.c.PK,
			Build:         buildinfo.Get(),
			DmsgConnected: dmsgConnected,
			DmsgSessions:  dmsgSessions,
		})
	}
}

// getPK serves GET /api/pk without auth for skybian's first-boot autoconfig, only with
// EnablePKEndpoint. The SW-Public header is a soft gate, not real auth.
func (hv *Hypervisor) getPK() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller := strings.TrimSpace(r.Header.Get("SW-Public"))
		if caller == "" {
			httputil.WriteJSON(w, r, http.StatusUnauthorized, struct {
				Error string `json:"error"`
			}{Error: "SW-Public header required"})
			return
		}
		var callerPK cipher.PubKey
		if err := callerPK.Set(caller); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, struct {
				Error string `json:"error"`
			}{Error: "SW-Public header is not a valid public key"})
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, struct {
			PublicKey cipher.PubKey `json:"public_key"`
		}{
			PublicKey: hv.c.PK,
		})
	}
}

func (hv *Hypervisor) getPty() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		// PtyUI is nil for conns without a pty UI, and dereferencing it would crash the visor.
		if ctx.PtyUI == nil || ctx.PtyUI.PtyUI == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, struct {
				Error string `json:"error"`
			}{Error: "pty UI not available for this visor"})
			return
		}
		customCommand := make(map[string][]string)
		customCommand["update"] = visorconfig.UpdateCommand()
		untilLogout(ctx.PtyUI.PtyUI.Handler(customCommand))(w, r)
	})
}

// untilLogout ends the request's context at a logout or a password change. The
// login is checked only when a request starts, and a terminal stays open.
func untilLogout(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			select {
			case <-usermanager.SessionEnded(ctx):
				cancel()
			case <-ctx.Done():
			}
		}()
		next(w, r.WithContext(ctx))
	}
}

// useCsrf reports whether state-changing requests need a CSRF token. A
// hypervisor with no visor behind it (tests) keeps the default, which is on.
func (hv *Hypervisor) useCsrf() bool {
	return hv.visor == nil || !hv.visor.opts.NoCSRF
}
