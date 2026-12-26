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

// restart restarts a visor with the Reload RPC. It returns 202 without waiting, because
// Reload tears down the RPC transport and cannot answer.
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
		// With ?since=N only entries after N are returned as RuntimeLogsDelta. Without it the
		// full array shape is kept for existing callers.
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

// rewardSystemGet fetches path from the reward system over dmsg only. The dmsg URL may be
// in either config field.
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
