// Package visor pkg/visor/reward_push.go c3-vis-core
// Pushes the node survey to the reward system over dmsg when its stored checksum differs, so
// eligibility does not depend on pulls. Address changes push at once.
package visor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

const (
	// rewardPushInterval is how often the survey checksum is checked. A full POST happens only
	// on change.
	rewardPushInterval = time.Hour
	// rewardPushWarmup delays the first attempt so dmsg + the first survey generation
	// have a chance to complete after boot.
	rewardPushWarmup = 2 * time.Minute
	// rewardPushHTTPTimeout bounds one checksum GET or survey POST over dmsg.
	rewardPushHTTPTimeout = 30 * time.Second
	// rewardPushMaxRespBytes caps the reward system's response body we read.
	rewardPushMaxRespBytes = 4096
)

// rewardSurveyPush runs the survey-push loop for the life of ctx (canceled on
// visor Suspend/close, so Resume starts a fresh loop rather than duplicating one).
func rewardSurveyPush(ctx context.Context, v *Visor, log *logging.Logger) {
	base := strings.TrimRight(v.conf.RewardSystemDmsg, "/")
	if !strings.HasPrefix(base, "dmsg://") {
		log.Debug("Reward survey push disabled: reward_system_dmsg not configured")
		return
	}
	checksumURL := base + "/node-info/stored-checksum"
	postURL := base + "/node-info"

	rewardPushLoop(ctx, v.survey.kick, rewardPushWarmup, rewardPushInterval, func() {
		v.pushSurveyOnce(ctx, log, checksumURL, postURL)
	})
}

// rewardPushLoop calls push after warmup, then every interval, and at once
// on kick.
func rewardPushLoop(ctx context.Context, kick <-chan struct{}, warmup, interval time.Duration, push func()) {
	timer := time.NewTimer(warmup)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-kick:
			timer.Stop()
		}
		push()
		timer.Reset(interval)
	}
}

// generateSurvey is GenerateSurvey, replaced in tests.
var generateSurvey = GenerateSurvey

// refreshRewardSurvey regenerates the survey and pushes it at once, in the
// background, so a new reward address counts without waiting for the hourly push.
func (v *Visor) refreshRewardSurvey() {
	go func() {
		generateSurvey(v, v.log, false)
		v.pushSurveyNow()
	}()
}

// pushSurveyNow asks the push loop to push the survey now.
func (v *Visor) pushSurveyNow() {
	select {
	case v.survey.kick <- struct{}{}:
	default:
	}
}

// pushSurveyOnce runs one conditional push. Network errors do not overwrite the verdict,
// which only a reward system response updates.
func (v *Visor) pushSurveyOnce(ctx context.Context, log *logging.Logger, checksumURL, postURL string) {
	if v.dmsgC == nil {
		return
	}
	// No address means nothing to push, unless it was just deleted. Then push once without it
	// so it stops being paid.
	v.survey.mu.RLock()
	survey, optOut := v.survey.data, false
	if survey.PubKey.Null() || strings.TrimSpace(survey.SkycoinAddress) == "" {
		survey, optOut = v.survey.optOut, true
	}
	v.survey.mu.RUnlock()
	if survey.PubKey.Null() {
		return
	}

	body, err := json.Marshal(survey)
	if err != nil {
		log.WithError(err).Warn("Reward survey push: failed to marshal survey")
		return
	}
	localHex := hex.EncodeToString(sha256Sum(body))

	client := &http.Client{
		Transport: v.dmsgURLTransport(),
		Timeout:   rewardPushHTTPTimeout,
	}

	// Conditional PUT: skip the POST if the reward system already holds this exact
	// survey. A failure here (unreachable / no stored copy) just falls through to POST.
	if remoteHex, err := fetchStoredChecksum(ctx, client, checksumURL); err == nil && remoteHex != "" && remoteHex == localHex {
		log.Debug("Reward survey push: reward system already has current survey; skipping")
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, postURL, bytes.NewReader(body))
	if err != nil {
		log.WithError(err).Warn("Reward survey push: failed to build request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		log.WithError(err).Debug("Reward survey push: POST failed (transient)")
		return
	}
	defer resp.Body.Close()                                                      //nolint:errcheck
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, rewardPushMaxRespBytes)) //nolint:errcheck

	var r struct {
		Stored   bool   `json:"stored"`
		Eligible bool   `json:"eligible"`
		Reason   string `json:"reason"`
		Error    string `json:"error"`
	}
	_ = json.Unmarshal(respBody, &r) //nolint:errcheck

	if optOut {
		if resp.StatusCode == http.StatusOK {
			v.survey.mu.Lock()
			v.survey.optOut = visorconfig.Survey{}
			v.survey.pushAttempted, v.survey.pushReason = false, ""
			v.survey.mu.Unlock()
			log.Info("Reward survey push: reward address removal sent")
		}
		return
	}

	v.survey.mu.Lock()
	v.survey.pushAttempted = true
	v.survey.pushAt = time.Now()
	switch {
	case resp.StatusCode == http.StatusOK && r.Eligible:
		v.survey.pushEligible = true
		v.survey.pushReason = ""
		log.Debug("Reward survey push: accepted (eligible)")
	case r.Reason != "":
		// The reward system explicitly judged this survey reward-ineligible
		// (e.g. version below floor). Surface it in the UI.
		v.survey.pushEligible = false
		v.survey.pushReason = r.Reason
		log.WithField("reason", r.Reason).Info("Reward survey push: rejected as ineligible")
	default:
		// A non-eligibility failure (pk mismatch, 5xx, malformed) — record the status
		// so the operator can see something is wrong, without a specific reason.
		v.survey.pushEligible = false
		if r.Error != "" {
			v.survey.pushReason = r.Error
		} else {
			v.survey.pushReason = fmt.Sprintf("reward system returned HTTP %d", resp.StatusCode)
		}
		log.WithField("status", resp.StatusCode).Warn("Reward survey push: not accepted")
	}
	v.survey.mu.Unlock()
}

// fetchStoredChecksum GETs the sha256 the reward system currently holds for the
// requesting visor's survey. Empty string (no error) means nothing is stored yet.
func fetchStoredChecksum(ctx context.Context, client *http.Client, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("stored-checksum returned HTTP %d", resp.StatusCode)
	}
	var r struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, rewardPushMaxRespBytes)).Decode(&r); err != nil {
		return "", err
	}
	return r.SHA256, nil
}

func sha256Sum(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}
