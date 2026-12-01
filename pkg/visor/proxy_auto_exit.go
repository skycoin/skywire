// Package visor pkg/visor/proxy_auto_exit.go c3-vis-core
package visor

import (
	"context"
	"fmt"
	mathrand "math/rand/v2"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// proxyExitCheckInterval is how often a held exit's client status is read.
// Reading it is free; a probe runs only when the client has lost its session.
const proxyExitCheckInterval = time.Minute

// proxyExitListInterval is how often a held auto exit is looked up in service
// discovery while its client is connected.
const proxyExitListInterval = 10 * time.Minute

// proxyExitPinRetryInterval is how often a failing pin is probed again, so its
// error clears once the exit comes back.
const proxyExitPinRetryInterval = 2 * time.Minute

// proxyExitChosenByVisor reports whether the configured --srv is the exit the
// visor recorded as its own pick, which the visor may replace.
func proxyExitChosenByVisor(srv, autoExit string) bool {
	return srv != "" && srv == autoExit
}

// proxyAutoExitReplace reports whether the visor should drop the exit it chose.
// listed holds the proxy servers service discovery returned (empty when the
// query failed) and verifyFailed whether an end to end probe just failed.
func proxyAutoExitReplace(exit string, listed []string, verifyFailed bool) bool {
	if verifyFailed {
		return true
	}
	return len(listed) > 0 && !slices.Contains(listed, exit)
}

// proxyExitPinError is the text shown for a pinned exit that does not relay.
func proxyExitPinError(pin string, listed []string, err error) string {
	where := ""
	if len(listed) > 0 && !slices.Contains(listed, pin) {
		where = " and is not listed in service discovery"
	}
	return fmt.Sprintf("pinned proxy exit %s is not relaying (%v)%s. It was set explicitly, so the visor keeps it. "+
		"Pick another with `skywire cli proxy list` and `skywire cli proxy start <pk>`, "+
		"or remove --srv from skysocks-client to let the visor choose", pin, err, where)
}

// PinnedProxyExitError returns why the pinned exit is not relaying, or "".
func (v *Visor) PinnedProxyExitError() string {
	if s := v.pinnedProxyExitError.Load(); s != nil {
		return *s
	}
	return ""
}

func (v *Visor) pinnedProxyExitErrorSet(msg string) {
	v.pinnedProxyExitError.Store(&msg)
}

// proxyClientConnected reports whether skysocks-client says it has a session.
// It reports Starting or Reconnecting whenever it has none.
func (v *Visor) proxyClientConnected() bool {
	if v.procM == nil {
		return false
	}
	proc, ok := v.procM.ProcByName(skyenv.SkysocksClientName)
	return ok && proc != nil && proc.DetailedStatus() == appserver.AppDetailedStatusRunning
}

// proxyServerKeys lists the proxy servers in service discovery, nil on error.
func (v *Visor) proxyServerKeys() []string {
	svcs, err := v.ProxyServers("", "")
	if err != nil {
		return nil
	}
	keys := make([]string, 0, len(svcs))
	for _, s := range svcs {
		keys = append(keys, s.Addr.PubKey().String())
	}
	return keys
}

// autoStartProxyClient keeps skysocks-client on a working exit. A pin is the
// operator's and is only verified and reported. Otherwise the visor picks an
// exit from service discovery, verifies it end to end, and replaces it when it
// stops relaying or leaves discovery. current is an exit the visor chose in an
// earlier session and the launcher already autostarted.
//
// Verification has to be end to end: route formation and even the SOCKS5
// CONNECT succeed against a zombie exit, so only a relayed HTTP response
// proves the exit works.
func (v *Visor) autoStartProxyClient(log *logging.Logger, pinned bool, current string) {
	ctx := v.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if pinned {
		v.holdPinnedProxyExit(ctx, log)
		return
	}
	failed := map[string]time.Time{}
	if current != "" {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		if v.proxyClientTakenOver(log, current, true) {
			return
		}
		if v.verifyProxyExit(ctx, log) {
			log.WithField("exit", current).Info("Proxy exit chosen in an earlier session verified end to end")
			if !v.holdAutoProxyExit(ctx, log, current) {
				return
			}
		}
		log.WithField("exit", current).Warn("proxy exit chosen by the visor stopped relaying; choosing another")
		failed[current] = time.Now()
		if v.proxyClientTakenOver(log, current, true) {
			return
		}
		_ = v.StopSkysocksClients() //nolint:errcheck
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
		svcs, err := v.ProxyServers("", "")
		if err != nil || len(svcs) == 0 {
			continue
		}
		// A handful of random candidates per cycle, skipping exits that failed
		// recently: a dead exit must not pin the loop.
		idx := mathrand.Perm(len(svcs)) //nolint:gosec // exit-candidate shuffle, not cryptographic
		tries := 0
		for _, i := range idx {
			if tries == 4 {
				break
			}
			select {
			case <-ctx.Done():
				return
			default:
			}
			pk := svcs[i].Addr.PubKey().String()
			if at, ok := failed[pk]; ok && time.Since(at) < proxyExitRecheckInterval {
				continue
			}
			tries++
			// The loop last left the client STOPPED; a client running now was
			// started by the operator in the meantime, and is theirs.
			if v.proxyClientTakenOver(log, "", false) {
				return
			}
			if err := v.startSkysocksClient(pk, true); err != nil {
				log.WithError(err).Debug("proxy-client auto-exit candidate failed to start; trying another")
				continue
			}
			if v.verifyProxyExit(ctx, log) {
				log.WithField("exit", pk).Info("Proxy client auto-started on a VERIFIED exit")
				if !v.holdAutoProxyExit(ctx, log, pk) {
					return
				}
				log.WithField("exit", pk).Warn("verified proxy exit stopped relaying; rotating")
			} else {
				log.WithField("exit", pk).Warn("proxy-client exit failed end-to-end verification; rotating")
			}
			failed[pk] = time.Now()
			if v.proxyClientTakenOver(log, pk, true) {
				return
			}
			_ = v.StopSkysocksClients() //nolint:errcheck
		}
	}
}

// holdAutoProxyExit keeps an exit the visor chose until it should be replaced.
// It returns true to rotate, and false when the visor is shutting down or the
// operator has re-pointed the client. The exit is probed when the client loses
// its session and every proxyExitRecheckInterval, which catches a zombie exit
// that keeps the session but relays nothing.
func (v *Visor) holdAutoProxyExit(ctx context.Context, log *logging.Logger, exit string) bool {
	lastVerify, lastList := time.Now(), time.Time{}
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(proxyExitCheckInterval):
		}
		if v.proxyClientTakenOver(log, exit, true) {
			return false
		}
		connected := v.proxyClientConnected()
		var listed []string
		if !connected || time.Since(lastList) >= proxyExitListInterval {
			listed, lastList = v.proxyServerKeys(), time.Now()
		}
		verifyFailed := false
		if !connected || time.Since(lastVerify) >= proxyExitRecheckInterval {
			verifyFailed = !v.verifyProxyExit(ctx, log)
			lastVerify = time.Now()
			if ctx.Err() != nil {
				return false
			}
		}
		if proxyAutoExitReplace(exit, listed, verifyFailed) {
			log.WithField("exit", exit).WithField("verify_failed", verifyFailed).
				Warn("proxy exit chosen by the visor is dead or no longer listed")
			return true
		}
	}
}

// holdPinnedProxyExit verifies the operator's pinned exit and keeps the result
// in PinnedProxyExitError, which app state and the browse error page show. A
// pin is never replaced: a failed probe also looks like a route still forming.
func (v *Visor) holdPinnedProxyExit(ctx context.Context, log *logging.Logger) {
	pin := v.PinnedProxyExit()
	wait := 15 * time.Second
	lastVerify := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = proxyExitCheckInterval
		if v.proxyClientTakenOver(log, pin, true) {
			v.pinnedProxyExitErrorSet("")
			return
		}
		failing := v.PinnedProxyExitError() != ""
		due := time.Since(lastVerify) >= proxyExitRecheckInterval ||
			(failing && time.Since(lastVerify) >= proxyExitPinRetryInterval) ||
			(!failing && !v.proxyClientConnected())
		if !due {
			continue
		}
		ok, verr := v.verifyProxyExitErr(ctx, log)
		lastVerify = time.Now()
		if ctx.Err() != nil {
			return
		}
		switch {
		case ok && failing:
			log.WithField("pinned_exit", pin).Info("Configured proxy exit relays again")
			v.pinnedProxyExitErrorSet("")
		case ok:
			log.WithField("pinned_exit", pin).Debug("Configured proxy exit verified end to end")
		default:
			msg := proxyExitPinError(pin, v.proxyServerKeys(), verr)
			if msg != v.PinnedProxyExitError() {
				log.Error(msg)
			}
			v.pinnedProxyExitErrorSet(msg)
		}
	}
}

// browseErrorText explains a failed browse fetch. When the fetch needed this
// visor's skysocks-client and it has no session, no site answered, so the text
// says the proxy is not connected instead of passing on a bare dial error.
func (v *Visor) browseErrorText(req BrowseClearnetRequest, err error) string {
	if !browseUsesOwnExit(req.Proxy, req.URL) || v.proxyClientConnected() {
		return err.Error()
	}
	exit := v.GetSkysocksClientAddress()
	return browseProxyDownText(exit, proxyExitChosenByVisor(exit, v.conf.ProxyAutoExit()), v.PinnedProxyExitError(), err)
}

// browseUsesOwnExit reports whether a browse fetch goes out through this
// visor's skysocks-client: a clearnet URL through a proxy on its own loopback.
func browseUsesOwnExit(proxyAddr, rawURL string) bool {
	if p := strings.TrimSpace(proxyAddr); p != "" {
		if !strings.Contains(p, "://") {
			p = "socks5://" + p
		}
		pu, err := url.Parse(p)
		if err != nil {
			return false
		}
		switch strings.ToLower(pu.Hostname()) {
		case "vnet", "localhost", "127.0.0.1", "::1":
		default:
			return false
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, s := range []string{".dmsg", ".skynet", ".skysocks", ".vnet", ".localhost"} {
		if strings.HasSuffix(h, s) {
			return false
		}
	}
	return h != "" && h != "localhost" && h != "vnet"
}

// browseProxyDownText is the browse error shown while skysocks-client has no
// session. exit is its --srv, chosenByVisor whether the visor picked it and
// pinError the pinned exit's verification failure.
func browseProxyDownText(exit string, chosenByVisor bool, pinError string, err error) string {
	head := "This visor's proxy is not connected, so the page was not fetched. No site returned this error."
	var detail string
	switch {
	case pinError != "":
		detail = pinError + "."
	case exit == "":
		detail = "The visor is choosing an exit from service discovery. Try again in a minute."
	case chosenByVisor:
		detail = "Its exit " + exit + " is not answering. The visor chose it and will switch to a live exit if it stays down."
	default:
		detail = "Its pinned exit " + exit + " has not connected yet."
	}
	return head + " " + detail + " (" + err.Error() + ")"
}
