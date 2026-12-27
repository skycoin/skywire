// Package rewardsserver pkg/deployment/rewards/server/survey_ingest.go c3-app-rewards
//
// Visor survey PUSH ingest. A visor POSTs its node-info survey to the reward
// system over dmsg instead of the reward system pulling it hourly. The survey is
// stored under the visor's DMSG-AUTHENTICATED source PK (RemoteAddr), so a visor
// can only ever write its own survey. The response tells the visor whether it is
// reward-eligible so the visor can surface that in the hypervisor UI (a rejected
// push becomes a red mark in the node-list reward column, distinct from the
// hyphen shown when no reward address is set).
//
// Storage target is log_backups/<pk>/node-info.json — the calc's authoritative
// source — so a pushed survey is available to the next calc run immediately,
// independent of the pull cycle's rsync (which matters because the pull is being
// reduced to a low-frequency fallback). The existing getlogs.sh age-out + the
// authoritative version prune over log_backups still apply. A stored survey that
// changes what the calculation reads asks the reward cycle to recalculate the
// unpaid day (Scheduler.SurveyStored).
package rewardsserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	version "github.com/hashicorp/go-version"

	"github.com/skycoin/skywire/pkg/deployment/rewards"
	"github.com/skycoin/skywire/pkg/httputil"
)

// maxSurveyBytes caps a pushed survey. Most are a few KB, the largest seen had 53 KB; this
// bounds a misbehaving/hostile sender.
const maxSurveyBytes = 256 * 1024

// maxSurveys caps the visors with a stored survey, since a key costs nothing.
var maxSurveys = 20000

// surveyPushMinVersion, when non-empty, is the minimum skywire version a pushed
// survey may report to be stored (reward version-eligibility gate). Empty = accept
// any parseable version and let the authoritative getlogs.sh prune over log_backups
// enforce the live floor. Set via --survey-min-version so the operator can track the
// current reward floor and give the visor an accurate eligible/ineligible signal.
var surveyPushMinVersion string

// registerSurveyIngestRoutes wires the visor survey-PUSH endpoints onto r1.
func registerSurveyIngestRoutes(r1 *http.ServeMux, wd string) {
	surveyDir := filepath.Join(wd, "log_backups")

	// POST /node-info — store the sender's own survey. Response contract:
	//   200 {"stored":true,"eligible":true}
	//   403 {"stored":false,"eligible":false,"reason":"..."}  (ineligible version)
	//   403 {"error":"..."}   (sender pushed a survey whose PK isn't its own)
	//   401/400/413 for auth / malformed / oversized.
	r1.HandleFunc("POST /node-info", func(w http.ResponseWriter, r *http.Request) {
		remotePK := rewards.RemotePK(r)
		if remotePK.Null() {
			httputil.WriteJSON(w, r, http.StatusUnauthorized, map[string]any{"error": "unauthenticated: no dmsg source pk"})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxSurveyBytes+1))
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]any{"error": "read body"})
			return
		}
		if len(body) > maxSurveyBytes {
			httputil.WriteJSON(w, r, http.StatusRequestEntityTooLarge, map[string]any{"error": "survey too large"})
			return
		}
		var meta struct {
			// The survey serializes its public key as "public_key" (see
			// visorconfig.Survey.PubKey json tag). Reading "pk" here left
			// PubKey empty for every push, so EqualFold below never matched
			// and every survey was rejected with "survey pk does not match
			// sender" (the visor↔reward push always failing on the UI).
			PubKey         string `json:"public_key"`
			SkywireVersion string `json:"skywire_version"`
		}
		if err := json.Unmarshal(body, &meta); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]any{"error": "invalid survey json"})
			return
		}
		// The survey must be the sender's own: its self-reported PK must equal the
		// dmsg-authenticated source PK. This is misbehavior, not an eligibility state.
		if !strings.EqualFold(meta.PubKey, remotePK.Hex()) {
			httputil.WriteJSON(w, r, http.StatusForbidden, map[string]any{"error": "survey pk does not match sender"})
			return
		}
		// Version gate: survey collection is the reward version-eligibility gate, so
		// an ineligible version is refused (and reported so the visor can show it).
		if surveyPushMinVersion != "" {
			if ok, reason := versionEligible(meta.SkywireVersion, surveyPushMinVersion); !ok {
				httputil.WriteJSON(w, r, http.StatusForbidden, map[string]any{"stored": false, "eligible": false, "reason": reason})
				return
			}
		}
		// Store under the AUTHENTICATED pk, atomically (tmp + rename) so a concurrent
		// reader/calc never sees a half-written survey.
		pkDir := filepath.Join(surveyDir, remotePK.Hex())
		if !fileExists(pkDir) {
			if stored, _ := os.ReadDir(surveyDir); len(stored) >= maxSurveys { //nolint:errcheck // no directory has none
				httputil.WriteJSON(w, r, http.StatusServiceUnavailable, map[string]any{"error": "too many surveys"})
				return
			}
		}
		if err := os.MkdirAll(pkDir, 0750); err != nil { //nolint:gosec // remotePK is the dmsg-authenticated sender
			httputil.WriteJSON(w, r, http.StatusInternalServerError, map[string]any{"error": "store"})
			return
		}
		dst := filepath.Join(pkDir, "node-info.json")
		old, _ := os.ReadFile(dst) //nolint:errcheck,gosec // no old survey reads as none
		// World-readable, like the surveys that are fetched.
		if err := writeFileAtomic(dst, body, 0o644); err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, map[string]any{"error": "write"})
			return
		}
		if s := currentScheduler(); s != nil {
			s.SurveyStored(remotePK.Hex(), old, body)
		}
		httputil.WriteJSON(w, r, http.StatusOK, map[string]any{"stored": true, "eligible": true})
	})

	// GET /node-info/stored-checksum — the sha256 the reward system currently holds
	// for the REQUESTER's own survey (keyed by the authenticated pk), so a visor can
	// skip an unchanged push (conditional PUT). Empty sha256 = nothing stored yet.
	r1.HandleFunc("GET /node-info/stored-checksum", func(w http.ResponseWriter, r *http.Request) {
		remotePK := rewards.RemotePK(r)
		if remotePK.Null() {
			httputil.WriteJSON(w, r, http.StatusUnauthorized, map[string]any{"error": "unauthenticated"})
			return
		}
		path := filepath.Join(surveyDir, remotePK.Hex(), "node-info.json")
		data, err := os.ReadFile(path) //nolint:gosec
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusOK, map[string]any{"sha256": ""})
			return
		}
		// The visor asks hourly and skips an unchanged push, so this request is
		// what shows its survey is current. cli log --cleanup ages surveys by mtime.
		now := time.Now()
		os.Chtimes(path, now, now) //nolint:errcheck,gosec // best effort; a failure only ages the file
		sum := sha256.Sum256(data)
		httputil.WriteJSON(w, r, http.StatusOK, map[string]any{"sha256": hex.EncodeToString(sum[:])})
	})
}

// versionEligible reports whether reported (the survey's skywire_version) is at
// least min. The build suffix (e.g. -abcdef1 or -dirty) is stripped, mirroring
// getlogs.sh. A bad min is treated as no gate (eligible); an unparseable reported
// version is ineligible.
func versionEligible(reported, min string) (bool, string) {
	base, _, _ := strings.Cut(reported, "-")
	rv, err := version.NewVersion(base)
	if err != nil {
		return false, "unparseable version " + reported
	}
	mv, err := version.NewVersion(min)
	if err != nil {
		return true, ""
	}
	if rv.LessThan(mv) {
		return false, "version " + base + " below reward floor " + min
	}
	return true, ""
}
