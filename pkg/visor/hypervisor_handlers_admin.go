// Package visor pkg/visor/hypervisor_handlers_admin.go c3-vis-core
package visor

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/pkg/visor/usermanager"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// restart restarts a whole visor through its existing Reload RPC: close the
// module stack, re-read the config from disk, run it again — the process
// stays, everything inside it is rebuilt.
//
// Fired and not waited on, because Reload cannot answer: it tears down the
// very RPC transport the call is riding, so the caller's outcome is an EOF
// whether the restart succeeded or the visor died. `cli visor reload` has
// always worked this way (goroutine + a fixed pause, then "Visor reloaded").
// So this route reports 202 — dispatched, not completed — and the caller
// learns the real outcome the honest way: the visor drops out of
// /api/visors-summary and comes back.
//
// The visor being connected at all is already established before we get
// here: visorCtx answers 404/503 for a PK this hypervisor cannot reach.
func (hv *Hypervisor) restart() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		api := ctx.API
		addr := ctx.Addr.PK
		go func() {
			// Expected on success (connection closed under the call) —
			// logged for the case where it is something else entirely.
			if err := api.Reload(); err != nil {
				hv.logger.WithError(err).WithField("visor_pk", addr).
					Debug("Reload RPC returned (an error is expected: the visor closes the connection).")
			}
		}()
		httputil.WriteJSON(w, r, http.StatusAccepted, restartResp{Restarting: true})
	})
}

// restartResp is the 202 body of the restart route: the request was
// dispatched, the visor's state is what the next summary poll says.
type restartResp struct {
	Restarting bool `json:"restarting"`
}

func (hv *Hypervisor) getRuntimeLogs() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		// Diff-streaming mode: caller passes ?since=N to receive
		// only entries with log_line > N. Returns the
		// RuntimeLogsDelta JSON shape ({entries, latest, dropped}).
		// When ?since is absent, the legacy full-buffer array shape
		// is returned for back-compat with existing callers (curl,
		// CLI clients without the cursor wired).
		if sinceStr := r.URL.Query().Get("since"); sinceStr != "" {
			since, parseErr := strconv.ParseInt(sinceStr, 10, 64)
			if parseErr != nil {
				httputil.WriteJSON(w, r, http.StatusBadRequest, fmt.Errorf("invalid since: %w", parseErr))
				return
			}
			delta, err := ctx.API.RuntimeLogsSince(since)
			if err != nil {
				httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
				return
			}
			httputil.WriteJSON(w, r, http.StatusOK, delta)
			return
		}

		logs, err := ctx.API.RuntimeLogs()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err = w.Write([]byte(logs))
		if err != nil {
			hv.visor.log.Errorf("Cannot write response: %s", err)
		}
	})
}

func (hv *Hypervisor) getRewardAddress() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		pts, err := ctx.API.GetRewardAddress()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, pts)
	})
}

func (hv *Hypervisor) putRewardAddress() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var reqBody *rewardconfig.Reward

		if err := httputil.ReadJSON(r, &reqBody); err != nil {
			if err != io.EOF {
				hv.log(r).Warnf("putRewardAddress request: %v", err)
			}
			httputil.WriteJSON(w, r, http.StatusBadRequest, usermanager.ErrMalformedRequest)
			return
		}

		canonical, xpub, err := rewardconfig.ValidateRewardSetting(reqBody.RewardAddress, reqBody.AcceptRisk)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		set := ctx.API.SetRewardAddress
		if !xpub {
			set = ctx.API.SetSingleRewardAddress
		}
		pConf, err := set(canonical)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, pConf)
	})
}

func (hv *Hypervisor) deleteRewardAddress() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		err := ctx.API.DeleteRewardAddress()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, struct{}{})
	})
}

// rewardSystemGet fetches path from the reward system over dmsg, the only
// way it is reached. The dmsg URL may live in either config field (the
// dmsg-only default stores it in the "http" field).
func (hv *Hypervisor) rewardSystemGet(path string) ([]byte, error) {
	if hv.visor == nil {
		return nil, errors.New("no reward system dmsg URL configured")
	}
	rewardDmsg := ""
	if hv.visor.conf != nil {
		rewardDmsg = hv.visor.conf.RewardSystemDmsg
		if !strings.HasPrefix(rewardDmsg, "dmsg://") {
			rewardDmsg = hv.visor.conf.RewardSystem
		}
	}
	if !strings.HasPrefix(rewardDmsg, "dmsg://") {
		rewardDmsg = deployment.Prod.RewardSystemDmsg
	}
	if !strings.HasPrefix(rewardDmsg, "dmsg://") {
		return nil, errors.New("no reward system dmsg URL configured")
	}
	log := hv.visor.MasterLogger().PackageLogger("reward_proxy")
	dmsgURL := rewardDmsg + "/" + path
	log.Debugf("Fetching reward data via DMSG: %s", dmsgURL)
	resp, err := hv.visor.DmsgHTTP(visorapi.DmsgHTTPRequest{
		URL:    dmsgURL,
		Method: "GET",
	})
	if err != nil {
		log.WithError(err).Warn("reward system DMSG fetch failed")
		return nil, fmt.Errorf("reward system unreachable over dmsg: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Warnf("reward system DMSG fetch returned status %d", resp.StatusCode)
		return nil, errors.New("reward system returned non-success over dmsg")
	}
	return resp.Body, nil
}

func (hv *Hypervisor) putIsPublic() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var req isPublicResp
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		if err := ctx.API.SetIsPublic(req.Public); err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, req)
	})
}
