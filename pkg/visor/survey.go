// Package visor pkg/visor/survey.go c3-vis-core
package visor

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/util/pathutil"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	visconf "github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// GenerateSurvey generates the system survey for reward eligibility verification.
// The survey is only generated if a valid reward address is set.
// Does not require root — only needs write access to the visor's local path.
func GenerateSurvey(v *Visor, log *logging.Logger, routine bool) {
	ctx := v.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	generateSurveyCtx(ctx, v, log, routine)
}

// generateSurveyCtx is GenerateSurvey ending when ctx does, so the daily routine
// and its retries do not outlive the visor that started them.
func generateSurveyCtx(ctx context.Context, v *Visor, log *logging.Logger, routine bool) {
	// wait sleeps for d and reports whether ctx is still live.
	wait := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	for {
		if ctx.Err() != nil {
			return
		}
		// Check for valid reward address: prefer config, fall back to reward file
		rewardAddress := strings.TrimSpace(v.conf.RewardAddress)
		if rewardAddress == "" {
			rewardAddressBytes, err := os.ReadFile(v.conf.LocalPath + "/" + skyenv.RewardFile) //nolint:gosec
			if err == nil {
				rewardAddress = strings.TrimSpace(string(rewardAddressBytes))
			}
		}
		if rewardAddress == "" {
			v.survey.mu.Lock()
			v.survey.data = visconf.Survey{}
			v.survey.mu.Unlock()
			log.Debug("No reward address set — survey not generated")
			if !routine {
				return
			}
			if !wait(24 * time.Hour) {
				return
			}
			continue
		}

		canonical, _, err := rewardconfig.ValidateRewardAddress(rewardAddress)
		if err != nil {
			log.WithError(err).Warn("Invalid reward address — survey not generated")
			if !routine {
				return
			}
			if !wait(24 * time.Hour) {
				return
			}
			continue
		}

		log.Info("Reward address: ", canonical)

		// Ensure the local directory exists and is writable
		if err := pathutil.EnsureDir(v.conf.LocalPath); err != nil {
			log.WithError(err).Errorf("Cannot create survey directory %s", v.conf.LocalPath)
			if !routine {
				return
			}
			if !wait(24 * time.Hour) {
				return
			}
			continue
		}

		// Generate the system survey (does not require root)
		survey, err := visconf.SystemSurvey()
		if err != nil {
			log.WithError(err).Error("Could not read system info for survey")
			if !routine {
				return
			}
			if !wait(24 * time.Hour) {
				return
			}
			continue
		}

		survey.PubKey = v.conf.PK
		survey.SkycoinAddress = canonical
		survey.ServicesURLs.DmsgDiscovery = v.conf.Dmsg.Discovery
		survey.ServicesURLs.TransportDiscovery = v.conf.Transport.Discovery
		survey.ServicesURLs.AddressResolver = v.conf.Transport.AddressResolver
		survey.ServicesURLs.RouteFinder = v.conf.Routing.RouteFinder
		survey.ServicesURLs.RouteSetupNodes = v.conf.EffectiveRouteSetupNodes()
		survey.ServicesURLs.TransportSetupPKs = v.conf.EffectiveTransportSetupPKs()
		survey.ServicesURLs.ServiceDiscovery = v.conf.Launcher.ServiceDisc
		survey.ServicesURLs.SurveyWhitelist = v.conf.EffectiveSurveyWhitelist()
		survey.ServicesURLs.StunServers = v.conf.StunServers
		// DMSG endpoints (dual-mode config)
		survey.ServicesURLs.DmsgDiscoveryDmsg = v.conf.Dmsg.DiscoveryDmsg
		survey.ServicesURLs.TransportDiscoveryDmsg = v.conf.Transport.DiscoveryDmsg
		survey.ServicesURLs.AddressResolverDmsg = v.conf.Transport.AddressResolverDmsg
		survey.ServicesURLs.ServiceDiscoveryDmsg = v.conf.Launcher.ServiceDiscDmsg
		survey.DmsgServers = v.dmsgC.ConnectedServersPK()

		// Get public IP from a DMSG server. The IP is required: a survey without
		// it cannot satisfy reward eligibility, so we keep retrying indefinitely
		// rather than producing a survey without an IP address.
		const (
			ipLookupAttemptTimeout = 30 * time.Second
			ipLookupRetryDelay     = 15 * time.Second
			// One-shot (non-routine) refreshes — e.g. the background goroutine
			// SetRewardAddress now spawns — give up after a few attempts so they
			// can't spin forever when dmsg IP lookup is unavailable. The periodic
			// survey (routine=true) still retries indefinitely and backstops it
			// once dmsg recovers.
			ipLookupOneShotMaxAttempts = 3
		)
		for attempt := 1; ; attempt++ {
			lookupCtx, cancel := context.WithTimeout(ctx, ipLookupAttemptTimeout)
			ipAddr, proof, err := v.dmsgC.LookupIPProof(lookupCtx, nil)
			cancel()
			if err == nil && ipAddr != nil {
				survey.IPAddr = ipAddr.String()
				survey.IPProof = &proof
				break
			}
			log.WithError(err).Warnf("Public IP lookup via dmsg failed (attempt %d) — retrying", attempt)
			if !routine && attempt >= ipLookupOneShotMaxAttempts {
				log.Warn("Giving up IP lookup for one-shot survey refresh; the periodic survey will retry")
				return
			}
			if !wait(ipLookupRetryDelay) {
				return
			}
		}

		log.Info("Generating system survey")
		v.survey.mu.Lock()
		v.survey.data = survey
		v.survey.mu.Unlock()

		// Save survey to file
		s, err := json.MarshalIndent(survey, "", "\t")
		if err != nil {
			log.WithError(err).Error("Could not marshal survey to JSON")
			if !routine {
				return
			}
			if !wait(24 * time.Hour) {
				return
			}
			continue
		}

		surveyPath := v.conf.LocalPath + "/" + skyenv.NodeInfo
		if err := os.WriteFile(surveyPath, s, 0644); err != nil { //nolint:gosec
			log.WithError(err).Errorf("Failed to write survey to %s (check directory permissions)", surveyPath)
			if !routine {
				return
			}
			if !wait(24 * time.Hour) {
				return
			}
			continue
		}

		log.Infof("Survey written to %s", surveyPath)

		if !routine {
			return
		}
		if !wait(24 * time.Hour) {
			return
		}
	}
}
