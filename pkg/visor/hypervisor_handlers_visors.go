// Package visor pkg/visor/hypervisor_handlers_visors.go c3-vis-core
package visor

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// provides overview of all visors.
func (hv *Hypervisor) getVisors() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Snapshot remote visors under lock, then release immediately
		hv.mu.RLock()
		type visorEntry struct {
			pk   cipher.PubKey
			conn Conn
		}
		remotes := make([]visorEntry, 0, len(hv.remoteVisors))
		for pk, c := range hv.remoteVisors {
			remotes = append(remotes, visorEntry{pk, c})
		}
		hv.mu.RUnlock()

		i := 0
		if hv.visor != nil {
			i++
		}
		overviews := make([]visorapi.Overview, len(remotes)+i)

		if hv.visor != nil {
			overview, err := hv.visor.Overview()
			if err != nil {
				hv.logger.WithError(err).Warn("Failed to obtain overview of this visor.")
				overview = &visorapi.Overview{PubKey: hv.visor.conf.PK}
			}
			overviews[0] = *overview
		}

		wg := new(sync.WaitGroup)
		wg.Add(len(remotes))
		for _, entry := range remotes {
			go func(pk cipher.PubKey, c Conn, idx int) {
				defer wg.Done()
				// Per-visor timeout prevents one dead visor from blocking everything
				done := make(chan struct{})
				var overview *visorapi.Overview
				go func() {
					var err error
					overview, err = c.API.Overview()
					if err != nil {
						hv.logger.WithError(err).WithField("pk", pk).Warn("Failed to obtain overview via RPC")
						overview = &visorapi.Overview{PubKey: pk}
					}
					close(done)
				}()
				select {
				case <-done:
					overviews[idx] = *overview
				case <-time.After(5 * time.Second):
					hv.logger.WithField("pk", pk).Warn("Remote visor RPC timed out (5s)")
					overviews[idx] = visorapi.Overview{PubKey: pk}
				}
			}(entry.pk, entry.conn, i)
			i++
		}
		wg.Wait()

		httputil.WriteJSON(w, r, http.StatusOK, overviews)
	}
}

// VisorTreeSection is one hypervisor's section of the tree. Visors may repeat across
// sections, but sections do not.
type VisorTreeSection struct {
	HypervisorPK cipher.PubKey      `json:"hypervisor_pk"`
	ViaChain     []cipher.PubKey    `json:"via_chain,omitempty"`
	Visors       []visorapi.Summary `json:"visors"`
	SubError     string             `json:"sub_error,omitempty"`
}

// VisorTreeResponse wraps the tree sections for the UI's main node
// list endpoint.
type VisorTreeResponse struct {
	Sections []VisorTreeSection `json:"sections"`
}

// visorTree is the local section and one section per direct remote that
// is itself a hypervisor, for the tree summary and the ui2 visor list.
func (hv *Hypervisor) visorTree() []VisorTreeSection {
	localPK := hv.visor.conf.PK

	// Build the local section with the same Summary code as /visors-summary.
	localVisors := hv.collectLocalVisorSummaries()
	sections := []VisorTreeSection{{
		HypervisorPK: localPK,
		ViaChain:     nil,
		Visors:       localVisors,
	}}

	// Each remote that is a hypervisor adds a section. Others are skipped silently.
	hv.mu.RLock()
	type remote struct {
		pk   cipher.PubKey
		conn Conn
	}
	remotes := make([]remote, 0, len(hv.remoteVisors))
	for pk, c := range hv.remoteVisors {
		remotes = append(remotes, remote{pk, c})
	}
	hv.mu.RUnlock()

	type subResult struct {
		hyperPK cipher.PubKey
		entries []visorapi.HVVisorEntry
		err     error
	}
	results := make([]subResult, len(remotes))
	var wg sync.WaitGroup
	wg.Add(len(remotes))
	for i, e := range remotes {
		go func(idx int, pk cipher.PubKey, api visorapi.API) {
			defer wg.Done()
			done := make(chan struct {
				vs  []visorapi.HVVisorEntry
				err error
			}, 1)
			go func() {
				vs, err := api.HVListDirectVisors()
				done <- struct {
					vs  []visorapi.HVVisorEntry
					err error
				}{vs, err}
			}()
			select {
			case r := <-done:
				results[idx] = subResult{pk, r.vs, r.err}
			case <-time.After(10 * time.Second):
				results[idx] = subResult{pk, nil, fmt.Errorf("timeout")}
			}
		}(i, e.pk, e.conn.API)
	}
	wg.Wait()

	rendered := map[cipher.PubKey]bool{localPK: true}
	for _, sr := range results {
		if rendered[sr.hyperPK] {
			continue
		}
		if sr.err != nil {
			// Skip remotes that are not hypervisors.
			// Keep in sync with isNotHypervisorErr() in rpc_hypervisor_proxy.go.
			if isNotHypervisorErr(sr.err) {
				continue
			}
			es := sr.err.Error()
			rendered[sr.hyperPK] = true
			sections = append(sections, VisorTreeSection{
				HypervisorPK: sr.hyperPK,
				ViaChain:     []cipher.PubKey{localPK},
				SubError:     es,
			})
			continue
		}
		rendered[sr.hyperPK] = true
		// Project to Summary so the UI table works for all sections. Fields not in HVVisorEntry
		// stay empty.
		visors := make([]visorapi.Summary, 0, len(sr.entries))
		type fetchTarget struct {
			idx int
			pk  cipher.PubKey
		}
		var fetchTargets []fetchTarget
		for i, e := range sr.entries {
			s := projectEntryToSummary(e)
			// Only the section's own hypervisor row gets the star, matched by PK in case the remote
			// wrongly marks another entry IsLocal.
			s.Hypervisor = e.PK == sr.hyperPK
			visors = append(visors, s)
			// Old sub-hypervisors send only a transport count (#2789), so fetch HVVisorSummary to get
			// the per-type breakdown.
			if e.Online && len(e.TransportSummaries) == 0 && e.Transports > 0 {
				fetchTargets = append(fetchTargets, fetchTarget{i, e.PK})
			}
		}
		// Fetch in parallel with a per-call timeout. On failure the row just shows the total.
		if len(fetchTargets) > 0 && hv.visor != nil {
			var fwg sync.WaitGroup
			fwg.Add(len(fetchTargets))
			for _, ft := range fetchTargets {
				go func(idx int, pk cipher.PubKey) {
					defer fwg.Done()
					done := make(chan *visorapi.Summary, 1)
					go func() {
						s, err := hv.visor.HVVisorSummary(pk)
						if err != nil {
							done <- nil
							return
						}
						done <- s
					}()
					select {
					case full := <-done:
						if full == nil || full.Overview == nil || len(full.Overview.Transports) == 0 {
							return
						}
						if visors[idx].Overview == nil {
							return
						}
						visors[idx].Overview.Transports = compactTransportSummaries(full.Overview.Transports)
					case <-time.After(5 * time.Second):
					}
				}(ft.idx, ft.pk)
			}
			fwg.Wait()
		}

		// Fill Hostname from summaryCache for sub-hypervisors that do not send it (#2808).
		hv.summaryCacheMx.RLock()
		for i := range visors {
			if visors[i].Overview == nil || visors[i].Overview.Hostname != "" {
				continue
			}
			cached, ok := hv.summaryCache[visors[i].Overview.PubKey]
			if !ok || cached.sum == nil || cached.sum.Overview == nil {
				continue
			}
			visors[i].Overview.Hostname = cached.sum.Overview.Hostname
		}
		hv.summaryCacheMx.RUnlock()

		sections = append(sections, VisorTreeSection{
			HypervisorPK: sr.hyperPK,
			ViaChain:     []cipher.PubKey{localPK},
			Visors:       visors,
		})
	}

	// Do not scrub the local section. A managed visor that is also a hypervisor must keep its
	// row there, while sections dedup by hypervisor PK.

	// A nil slice marshals to null, which crashes the hvui's map and hangs the UI, so make
	// every section's visors an empty array.
	for i := range sections {
		if sections[i].Visors == nil {
			sections[i].Visors = []visorapi.Summary{}
		}
	}
	return sections
}

// collectLocalVisorSummaries returns the main node list's summaries, so the tree endpoint
// can reuse them.
func (hv *Hypervisor) collectLocalVisorSummaries() []visorapi.Summary {
	// Serve the existing handler into a buffer to keep its cleanup and caching.
	rec := newBufferingResponseRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/api/visors-summary", nil) //nolint:errcheck
	hv.getAllVisorsSummary()(rec, req)
	var out []visorapi.Summary
	if err := rec.decode(&out); err != nil {
		hv.logger.WithError(err).Warn("getVisorsTreeSummary: failed to decode local section")
		return nil
	}
	return out
}

// compactTransportSummaries keeps only type and initiator, which is all the node list
// reads and cuts most of the payload. JSON keys are unchanged for older hvui.
func compactTransportSummaries(in []*visorapi.TransportSummary) []*visorapi.TransportSummary {
	if len(in) == 0 {
		return in
	}
	out := make([]*visorapi.TransportSummary, len(in))
	for i, t := range in {
		if t == nil {
			continue
		}
		out[i] = &visorapi.TransportSummary{Type: t.Type, Initiator: t.Initiator}
	}
	return out
}

// compactSummaryTransports compacts a list's transports. It copies Overview because the
// original is shared with hv.summaryCache.
func compactSummaryTransports(in []visorapi.Summary) []visorapi.Summary {
	for i := range in {
		ov := in[i].Overview
		if ov == nil || len(ov.Transports) == 0 {
			continue
		}
		cp := *ov
		cp.Transports = compactTransportSummaries(ov.Transports)
		in[i].Overview = &cp
	}
	return in
}

// projectEntryTransports returns the entry's transports, or placeholders matching the
// count from sub-hypervisors older than #2789.
func projectEntryTransports(e visorapi.HVVisorEntry) []*visorapi.TransportSummary {
	if len(e.TransportSummaries) > 0 {
		// Compact here too, since older sub-hypervisors send full detail.
		return compactTransportSummaries(e.TransportSummaries)
	}
	if e.Transports <= 0 {
		return nil
	}
	out := make([]*visorapi.TransportSummary, e.Transports)
	for i := range out {
		out[i] = &visorapi.TransportSummary{Type: types.Type("?")}
	}
	return out
}

// projectEntryToSummary fills the Summary fields the node list reads. The rest stay zero,
// which the UI guards against.
func projectEntryToSummary(e visorapi.HVVisorEntry) visorapi.Summary {
	overview := &visorapi.Overview{
		PubKey:       e.PK,
		LocalIP:      e.LocalIP,
		PublicIP:     e.PublicIP,
		CountryCode:  e.CountryCode,
		SymmetricNAT: e.SymmetricNAT,
		// Hostname is the hvui's default label.
		Hostname: e.Hostname,
		BuildInfo: &buildinfo.Info{
			Version: e.Version,
		},
		Transports: projectEntryTransports(e),
	}
	for _, name := range e.RunningApps {
		app := &appserver.AppState{Status: appserver.AppStatusRunning}
		app.Name = name
		overview.Apps = append(overview.Apps, app)
	}
	// An online entry with no ServicesHealth (older than #2784) is shown healthy, not
	// unknown. Offline entries keep empty Health for the red dot.
	var health *visorapi.HealthInfo
	if e.ServicesHealth != "" {
		health = &visorapi.HealthInfo{ServicesHealth: e.ServicesHealth}
	} else if e.Online {
		health = &visorapi.HealthInfo{ServicesHealth: "healthy"}
	}
	// Only the sub-hypervisor's own row, flagged IsLocal, gets the star in its section.
	return visorapi.Summary{
		Overview:      overview,
		Health:        health,
		BuildTag:      e.BuildTag,
		Uptime:        e.Uptime,
		Online:        e.Online,
		Hypervisor:    e.Local,
		RewardAddress: e.RewardAddress,
		ConfigVersion: e.ConfigVersion,

		DMSGServers:       e.DMSGServers,
		PublicAutoconnect: e.PublicAutoconnect,
		Public:            e.Public,
		LastSeenAt:        e.LastSeenAt,
	}
}

// bufferingResponseRecorder is a minimal ResponseWriter that captures the body, without
// importing httptest.
type bufferingResponseRecorder struct {
	hdr  http.Header
	code int
	body []byte
}

func newBufferingResponseRecorder() *bufferingResponseRecorder {
	return &bufferingResponseRecorder{hdr: http.Header{}}
}

func (r *bufferingResponseRecorder) Header() http.Header  { return r.hdr }
func (r *bufferingResponseRecorder) WriteHeader(code int) { r.code = code }
func (r *bufferingResponseRecorder) Write(b []byte) (int, error) {
	r.body = append(r.body, b...)
	return len(b), nil
}
func (r *bufferingResponseRecorder) decode(v any) error {
	if len(r.body) == 0 {
		return fmt.Errorf("empty body")
	}
	return json.Unmarshal(r.body, v)
}

// provides overview of single visor.
func (hv *Hypervisor) getVisor() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		overview, err := ctx.API.Overview()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}

		httputil.WriteJSON(w, r, http.StatusOK, overview)
	})
}

// provides extra summary of single visor.
func (hv *Hypervisor) getVisorSummary() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		summary, err := ctx.API.Summary()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}

		dmsgStats := make(map[string]dmsgtracker.DmsgClientSummary)
		dSummary := hv.getDmsgSummary()
		for _, stat := range dSummary {
			dmsgStats[stat.PK.String()] = stat
		}

		if stat, ok := dmsgStats[summary.Overview.PubKey.String()]; ok {
			summary.DmsgStats = &stat
		}
		// If stats not found, leave DmsgStats as nil (don't create empty struct with 0ms latency)
		one := []visorapi.Summary{*summary}
		hv.roundTripAttach(one, time.Now())
		summary = &one[0]

		// Check if this is the local visor (hypervisor)
		summary.Hypervisor = summary.Overview.PubKey == hv.visor.conf.PK

		httputil.WriteJSON(w, r, http.StatusOK, summary)
	})
}

// getNetworkView serves the network table of `cli sd`, cached for 5 minutes on the visor.
// ?refresh=true forces a rebuild.
func (hv *Hypervisor) getNetworkView() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var (
			resp *visorapi.NetworkViewResponse
			err  error
		)
		if r.URL.Query().Get("refresh") == "true" {
			resp, err = hv.visor.NetworkViewRefresh()
		} else {
			resp, err = hv.visor.NetworkView()
		}
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, resp)
	}
}

func (hv *Hypervisor) getAllVisorsSummary() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		compact := hv.allVisorSummaries()
		hv.writeStreamedJSON(w, r, compact, func(w io.Writer) error { return writeJSONArray(w, compact) })
	}
}

// allVisorSummaries is the node list: this visor and every visor connected
// or cached, with the per-transport detail compacted.
func (hv *Hypervisor) allVisorSummaries() []visorapi.Summary {
	// Get DMSG stats first (uses its own lock internally)
	dmsgStats := make(map[string]dmsgtracker.DmsgClientSummary)
	for _, stat := range hv.getDmsgSummary() {
		dmsgStats[stat.PK.String()] = stat
	}

	// Snapshot remote visors under lock, then release immediately
	hv.mu.RLock()
	type visorEntry struct {
		pk   cipher.PubKey
		conn Conn
	}
	remotes := make([]visorEntry, 0, len(hv.remoteVisors))
	for pk, c := range hv.remoteVisors {
		remotes = append(remotes, visorEntry{pk, c})
	}
	hv.mu.RUnlock()

	summaries := make([]visorapi.Summary, 0, len(remotes)+1)

	// Local visor summary
	summary, err := hv.visor.Summary()
	if err != nil {
		hv.logger.WithError(err).Warn("Failed to obtain summary of this visor.")
		summary = &visorapi.Summary{
			Overview: &visorapi.Overview{PubKey: hv.visor.conf.PK},
			Health:   &visorapi.HealthInfo{},
		}
	}
	summaries = append(summaries, makeSummaryResp(err == nil, true, summary))

	// The 5s outer cap keeps the UI quick. The cache is updated in the inner goroutine, so a
	// slower Summary still refreshes it.
	var mu sync.Mutex
	// deadVisors are evicted after wg.Wait. The failed API is kept so that a peer that
	// re-registered meanwhile does not lose its new conn.
	type deadVisor struct {
		pk  cipher.PubKey
		api visorapi.API
	}
	var deadVisors []deadVisor
	wg := new(sync.WaitGroup)
	wg.Add(len(remotes))

	// A cache refreshed within cacheFreshWindow counts as live even if this round timed out,
	// which avoids flicker when an idle stream closes.

	for _, entry := range remotes {
		go func(pk cipher.PubKey, c Conn) {
			defer wg.Done()

			type rpcResult struct {
				sum    *visorapi.Summary
				rpcErr error
			}
			resultCh := make(chan rpcResult, 1)
			go func() {
				s, e := c.API.Summary()
				if e == nil && s != nil {
					// Cache here, not in the outer select, so results after the 5s timeout still refresh the
					// cache (#2842).
					now := time.Now().UTC()
					cached := *s
					hv.summaryCacheMx.Lock()
					hv.summaryCache[pk] = cachedSummary{sum: &cached, seenAt: now}
					hv.summaryCacheMx.Unlock()
				}
				resultCh <- rpcResult{s, e}
			}()

			select {
			case r := <-resultCh:
				if r.rpcErr == nil {
					now := time.Now().UTC()
					resp := makeSummaryResp(true, false, r.sum)
					resp.State = alerts.StateOnline
					resp.LastSeenAt = &now
					mu.Lock()
					summaries = append(summaries, resp)
					mu.Unlock()
					return
				}
				// Evict only on errors within the 5s budget (#2842). Evicting late returns kicked slow
				// peers into redialing and made the list flicker.
				hv.logger.WithError(r.rpcErr).WithField("pk", pk).Warn("Failed to obtain summary via RPC")
				mu.Lock()
				deadVisors = append(deadVisors, deadVisor{pk: pk, api: c.API})
				mu.Unlock()
			case <-time.After(5 * time.Second):
				hv.logger.WithField("pk", pk).
					Warn("Remote visor summary RPC slow (>5s); using cache, background-updating")
			}

			// Live fetch didn't return success in time — try the cache.
			hv.summaryCacheMx.RLock()
			cached, ok := hv.summaryCache[pk]
			hv.summaryCacheMx.RUnlock()
			if !ok {
				return
			}
			stale := *cached.sum
			// The same state hv ls and the alerts use: a slow peer whose
			// last poll answered recently is still online.
			state := hv.visorState(pk, time.Now())
			seenAt := cached.seenAt
			resp := makeSummaryResp(state == alerts.StateOnline, false, &stale)
			resp.State = state
			resp.LastSeenAt = &seenAt
			if state != alerts.StateOnline {
				offlineSince := time.Now().UTC()
				resp.OfflineSince = &offlineSince
			}
			mu.Lock()
			summaries = append(summaries, resp)
			mu.Unlock()
		}(entry.pk, entry.conn)
	}
	wg.Wait()

	// No goroutine reads the Conns now, so delete the broken ones. The cache keeps their rows
	// visible until the peer redials.
	if len(deadVisors) > 0 {
		hv.mu.Lock()
		for _, d := range deadVisors {
			// Evict only if the entry is still the failed conn, not a newer registration.
			if cur, ok := hv.remoteVisors[d.pk]; ok && cur.API == d.api {
				delete(hv.remoteVisors, d.pk)
			}
		}
		hv.mu.Unlock()
	}

	// Add cached rows for visors missing this round, so a cleaned up visor stays listed as
	// offline instead of disappearing.
	rendered := make(map[cipher.PubKey]struct{}, len(summaries))
	for _, s := range summaries {
		if s.Overview != nil {
			rendered[s.Overview.PubKey] = struct{}{}
		}
	}
	type sweptRow struct {
		pk     cipher.PubKey
		sum    visorapi.Summary
		seenAt time.Time
	}
	var swept []sweptRow
	hv.summaryCacheMx.RLock()
	for pk, cached := range hv.summaryCache {
		if _, already := rendered[pk]; already {
			continue
		}
		swept = append(swept, sweptRow{pk, *cached.sum, cached.seenAt})
	}
	hv.summaryCacheMx.RUnlock()
	// visorState takes the cache lock itself, so it runs after the sweep.
	for i := range swept {
		row := &swept[i]
		state := hv.visorState(row.pk, time.Now())
		resp := makeSummaryResp(state == alerts.StateOnline, false, &row.sum)
		resp.State = state
		resp.LastSeenAt = &row.seenAt
		if state != alerts.StateOnline {
			offlineSince := time.Now().UTC()
			resp.OfflineSince = &offlineSince
		}
		summaries = append(summaries, resp)
	}

	// Attach DMSG stats
	for i := 0; i < len(summaries); i++ {
		if stat, ok := dmsgStats[summaries[i].Overview.PubKey.String()]; ok {
			summaries[i].DmsgStats = &stat
		}
	}
	hv.roundTripAttach(summaries, time.Now())

	return compactSummaryTransports(summaries)
}
