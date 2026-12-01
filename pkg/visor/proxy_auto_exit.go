// Package visor pkg/visor/proxy_auto_exit.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// proxyExitCheckInterval is how often a held exit's client status is read.
// Reading it is free; a probe runs only when the client has lost its session.
const proxyExitCheckInterval = time.Minute

// proxyExitPinRetryInterval is how often a failing pin is probed again, so its
// error clears once the exit comes back.
const proxyExitPinRetryInterval = 2 * time.Minute

// proxyAutoExitReplace reports whether the visor should drop the exit it chose.
// listed holds the proxy servers service discovery returned (empty when the
// query failed) and verifyFailed whether an end to end probe just failed.
func proxyAutoExitReplace(exit string, listed []string, verifyFailed bool) bool {
	if verifyFailed {
		return true
	}
	return len(listed) > 0 && !slices.Contains(listed, exit)
}

// proxyAutoTakenOver reports whether the operator has taken skysocks-client
// from the auto-exit loop. The loop never writes --srv, so any configured key
// is the operator's, as is a client running when the loop left it stopped.
func proxyAutoTakenOver(configured string, running, expectRunning bool) bool {
	return configured != "" || (running && !expectRunning)
}

// skysocksClientArgsWithExit returns the configured args with --srv set to pk,
// adding --addr when absent and --spare-srv when spares are given and the
// operator set none. The config itself is not touched.
func skysocksClientArgsWithExit(args []string, pk string, spares []string) []string {
	out := make([]string, 0, len(args)+4)
	for i := 0; i < len(args); i++ {
		if args[i] == "--srv" {
			i++
			continue
		}
		out = append(out, args[i])
	}
	if len(out) == 0 {
		out = append(out, "app", skyenv.SkysocksClientName)
	}
	if !argsContain(out, "--addr") {
		out = append(out, "--addr", skyenv.SkysocksClientAddr)
	}
	if len(spares) > 0 && !argsContain(out, "--spare-srv") {
		out = append(out, "--spare-srv", strings.Join(spares, ","))
	}
	return append(out, "--srv", pk)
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

// ProxyAutoExit returns the exit the auto-exit loop is running skysocks-client
// on, or "". It lives only in memory.
func (v *Visor) ProxyAutoExit() string {
	if s := v.proxyAutoExit.Load(); s != nil {
		return *s
	}
	return ""
}

func (v *Visor) proxyAutoExitSet(pk string) {
	v.proxyAutoExit.Store(&pk)
}

// skysocksClientStartAuto starts skysocks-client on an exit the visor chose,
// with spares the client keeps warm and fails over to without a restart. The
// keys go into the start args only and are never written to the config.
func (v *Visor) skysocksClientStartAuto(pk string, spares []string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if v.procM == nil {
		return ErrProcNotAvailable
	}
	i := slices.IndexFunc(v.conf.Launcher.Apps, func(ac appserver.AppConfig) bool {
		return ac.Name == skyenv.SkysocksClientName
	})
	if i < 0 {
		return errors.New("no skysocks-client app configuration found")
	}
	args := skysocksClientArgsWithExit(v.conf.Launcher.Apps[i].Args, pk, spares)
	v.proxyAutoExitSet(pk)
	if err := v.appL.StartApp(skyenv.SkysocksClientName, args, nil); err != nil {
		v.proxyAutoExitSet("")
		return err
	}
	return nil
}

// proxyAutoClientTakenOver is proxyAutoTakenOver on the live client, and logs
// when the loop stands down.
func (v *Visor) proxyAutoClientTakenOver(log *logging.Logger, expectRunning bool) bool {
	configured := v.GetSkysocksClientAddress()
	running := false
	if v.procM != nil {
		proc, ok := v.procM.ProcByName(skyenv.SkysocksClientName)
		running = ok && proc != nil
	}
	if !proxyAutoTakenOver(configured, running, expectRunning) {
		return false
	}
	v.proxyAutoExitSet("")
	log.WithField("configured_exit", configured).Info("proxy client taken over by the operator; auto-exit rotation stands down")
	return true
}

// skysocksClientApp reports whether a launcher entry is a skysocks client: the
// skysocks-client entry, or one added under another name that runs its binary.
// A browser visor's entry carries no binary token in its args.
func skysocksClientApp(name string, args []string) bool {
	return name == skyenv.SkysocksClientName || slices.Contains(args, skyenv.SkysocksClientName)
}

// proxyAutoClientStop stops the client the loop started, forgets its exit, and
// waits up to 10s for the proc to go, so the next takeover check does not read
// the client being stopped as one the operator started.
func (v *Visor) proxyAutoClientStop(ctx context.Context) {
	v.proxyAutoExitSet("")
	_ = v.StopSkysocksClients() //nolint:errcheck
	for range 20 {
		if v.procM == nil {
			return
		}
		if proc, ok := v.procM.ProcByName(skyenv.SkysocksClientName); !ok || proc == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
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
// operator's and is only verified and reported. Otherwise the visor picks a
// random exit from service discovery, verifies it end to end, and picks again
// when it stops relaying or leaves discovery. The pick is never persisted, so
// every start chooses afresh.
//
// Verification has to be end to end: route formation and even the SOCKS5
// CONNECT succeed against a zombie exit, so only a relayed HTTP response
// proves the exit works.
func (v *Visor) autoStartProxyClient(log *logging.Logger, pinned bool) {
	ctx := v.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if pinned {
		v.holdPinnedProxyExit(ctx, log)
		return
	}
	failed := map[string]time.Time{}
	// The first pick runs at once; only a retry waits.
	wait := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 10 * time.Second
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
			if v.proxyAutoClientTakenOver(log, false) {
				return
			}
			if err := v.skysocksClientStartAuto(pk, proxyAutoSpares(svcKeys(svcs, idx), pk, failed)); err != nil {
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
			if v.proxyAutoClientTakenOver(log, true) {
				return
			}
			v.proxyAutoClientStop(ctx)
		}
	}
}

// holdAutoProxyExit keeps an exit the visor chose until it should be replaced.
// It returns true to rotate, and false when the visor is shutting down or the
// operator has taken the client over. The exit is probed when the client loses
// its session and every proxyExitRecheckInterval, which catches a zombie exit
// that keeps the session but relays nothing.
func (v *Visor) holdAutoProxyExit(ctx context.Context, log *logging.Logger, exit string) bool {
	lastVerify := time.Now()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(proxyExitCheckInterval):
		}
		if v.proxyAutoClientTakenOver(log, true) {
			return false
		}
		connected := v.proxyClientConnected()
		// A connected client may already be on a spare exit, so the first
		// exit leaving discovery says nothing about it.
		var listed []string
		if !connected {
			listed = v.proxyServerKeys()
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
	if auto := v.ProxyAutoExit(); auto != "" {
		return browseProxyDownText(auto, true, "", err)
	}
	return browseProxyDownText(v.GetSkysocksClientAddress(), false, v.PinnedProxyExitError(), err)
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

// proxyAutoSpareCount is how many random spare exits the client is handed. It
// keeps one warm and moves to the next when that one fails.
const proxyAutoSpareCount = 8

// proxyAutoSpares returns up to proxyAutoSpareCount exits from keys, in their
// given random order, other than exit and those that failed recently.
func proxyAutoSpares(keys []string, exit string, failed map[string]time.Time) []string {
	var out []string
	for _, k := range keys {
		if len(out) == proxyAutoSpareCount {
			break
		}
		if at, ok := failed[k]; k == exit || (ok && time.Since(at) < proxyExitRecheckInterval) {
			continue
		}
		out = append(out, k)
	}
	return out
}

// svcKeys returns the proxy servers' keys in the order idx gives.
func svcKeys(svcs []servicedisc.Service, idx []int) []string {
	keys := make([]string, 0, len(idx))
	for _, i := range idx {
		keys = append(keys, svcs[i].Addr.PubKey().String())
	}
	return keys
}
