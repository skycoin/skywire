// Package rewardsserver pkg/deployment/rewards/server/survey_ingest.go c3-app-rewards
//
// Visor survey push ingest over dmsg, stored under the authenticated PK so a visor writes
// only its own, to log_backups/<pk>/node-info.json. The reply gives eligibility.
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

// surveyPushMinVersion is the minimum version a pushed survey may report
// (--survey-min-version). Empty accepts any, leaving getlogs.sh's prune to enforce it.
var surveyPushMinVersion string

// registerSurveyIngestRoutes wires the visor survey-PUSH endpoints onto r1.
func registerSurveyIngestRoutes(r1 *http.ServeMux, wd string) {
	surveyDir := filepath.Join(wd, "log_backups")

	// Replies 200 stored, 403 for an ineligible version (with reason) or a foreign PK, and
	// 401/400/413 for auth, malformed or oversized.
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
			// The tag must be "public_key" (visorconfig.Survey.PubKey), or every push is rejected.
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

	// Returns the sha256 of the requester's stored survey, or empty, so it can skip an
	// unchanged push.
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

// versionEligible reports whether reported (build suffix stripped) is at least min.
// A bad min means no gate, and an unparseable reported version is ineligible.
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
