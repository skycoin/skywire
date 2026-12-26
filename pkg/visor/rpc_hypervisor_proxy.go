// Package visor pkg/visor/rpc_hypervisor_proxy.go c3-vis-core
// RPCs that proxy through the hypervisor's DMSG connections, so CLI and TUI can reach remote
// visors without transports.
package visor

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// sortHVVisorEntries keeps lists stable, ordering local first, then same public IP (same
// site), then any public IP, then PK.
func sortHVVisorEntries(entries []visorapi.HVVisorEntry, localPublicIP string) {
	bucket := func(e *visorapi.HVVisorEntry) int {
		switch {
		case e.Local:
			return 0
		case localPublicIP != "" && e.PublicIP == localPublicIP:
			return 1
		case e.PublicIP != "":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		bi, bj := bucket(&entries[i]), bucket(&entries[j])
		if bi != bj {
			return bi < bj
		}
		return entries[i].PK.Hex() < entries[j].PK.Hex()
	})
}

func populateEntryFromSummary(entry *visorapi.HVVisorEntry, summary *visorapi.Summary) {
	entry.Version = summary.Overview.BuildInfo.Version
	entry.BuildTag = summary.BuildTag
	entry.Uptime = summary.Uptime
	entry.LocalIP = summary.Overview.LocalIP
	entry.PublicIP = summary.Overview.PublicIP
	entry.CountryCode = summary.Overview.CountryCode
	entry.SymmetricNAT = summary.Overview.SymmetricNAT
	entry.Transports = len(summary.Overview.Transports)
	// Keep only type and direction, since full detail put megabytes on dmsg each poll.
	entry.TransportSummaries = compactTransportSummaries(summary.Overview.Transports)
	entry.Apps = len(summary.Overview.Apps)
	entry.ConfigVersion = summary.ConfigVersion
	entry.RewardAddress = summary.RewardAddress
	entry.Hostname = summary.Overview.Hostname
	entry.Load = summary.Load
	// The visor's configured hypervisors, which only it knows. `hv ls` shows them.
	entry.Hypervisors = summary.Overview.Hypervisors
	entry.DMSGServers = summary.DMSGServers
	entry.PublicAutoconnect = summary.PublicAutoconnect
	entry.Public = summary.Public
	for _, a := range summary.Overview.Apps {
		if a != nil && a.Status == appserver.AppStatusRunning {
			entry.RunningApps = append(entry.RunningApps, a.Name)
		}
	}
	if summary.Health != nil {
		entry.ServicesHealth = summary.Health.ServicesHealth
	}
}

// HVListDirectVisors returns only directly connected visors, not those of sub-hypervisors.
// The local visor is included when it runs a hypervisor.
func (v *Visor) HVListDirectVisors() ([]visorapi.HVVisorEntry, error) {
	if v.hvInstance == nil {
		return nil, fmt.Errorf("hypervisor not running")
	}
	if !v.hvInstance.Enabled() {
		return nil, fmt.Errorf("hypervisor not enabled")
	}

	hv := v.hvInstance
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

	log := logging.MustGetLogger("hv_list_direct_visors")

	results := make([]visorapi.HVVisorEntry, len(remotes))
	var wg sync.WaitGroup
	wg.Add(len(remotes))
	for i, e := range remotes {
		go func(idx int, pk cipher.PubKey, api visorapi.API) {
			defer wg.Done()
			results[idx] = hvVisorEntryFor(hv, pk, api, log, "HVListDirectVisors")
		}(i, e.pk, e.conn.API)
	}
	wg.Wait()
	skip := map[cipher.PubKey]bool{v.conf.PK: true}
	for _, e := range remotes {
		skip[e.pk] = true
	}
	results = append(results, hv.offlineKnownEntries(skip)...)

	// Build the local entry first so we can use its PublicIP as the
	// "LAN-adjacent" sort key for the remote entries.
	var localEntry visorapi.HVVisorEntry
	localFound := false
	if hv.visor != nil {
		localEntry = visorapi.HVVisorEntry{PK: v.conf.PK, Online: true, Local: true}
		if localSummary, err := v.Summary(); err == nil {
			populateEntryFromSummary(&localEntry, localSummary)
		}
		localFound = true
	}
	sortHVVisorEntries(results, localEntry.PublicIP)
	if localFound {
		results = append([]visorapi.HVVisorEntry{localEntry}, results...)
	}
	return results, nil
}

// HVListVisors returns summaries of all visors connected to this hypervisor.
func (v *Visor) HVListVisors() ([]visorapi.HVVisorEntry, error) {
	if v.hvInstance == nil {
		return nil, fmt.Errorf("hypervisor not running")
	}
	if !v.hvInstance.Enabled() {
		return nil, fmt.Errorf("hypervisor not enabled")
	}

	hv := v.hvInstance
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

	log := logging.MustGetLogger("hv_list_visors")

	// Query each visor in parallel with a per-visor timeout
	results := make([]visorapi.HVVisorEntry, len(remotes))
	var wg sync.WaitGroup
	wg.Add(len(remotes))

	for i, e := range remotes {
		go func(idx int, pk cipher.PubKey, api visorapi.API) {
			defer wg.Done()
			results[idx] = hvVisorEntryFor(hv, pk, api, log, "HVListVisors")
		}(i, e.pk, e.conn.API)
	}
	wg.Wait()
	skip := map[cipher.PubKey]bool{v.conf.PK: true}
	for _, e := range remotes {
		skip[e.pk] = true
	}
	results = append(results, hv.offlineKnownEntries(skip)...)

	// The final sort puts IsLocal on top, so insert position does not matter.
	var localEntry visorapi.HVVisorEntry
	if hv.visor != nil {
		localEntry = visorapi.HVVisorEntry{PK: v.conf.PK, Online: true, Local: true}
		if localSummary, err := v.Summary(); err == nil {
			populateEntryFromSummary(&localEntry, localSummary)
		}
		results = append(results, localEntry)
	}

	// Add visors of sub-hypervisors, tagged ProxiedVia for writes. Skipping known PKs stops
	// mutual hypervisor loops.
	seen := make(map[cipher.PubKey]bool, len(results))
	for _, e := range results {
		seen[e.PK] = true
	}
	subResults := make([][]visorapi.HVVisorEntry, len(remotes))
	subPKs := make([]cipher.PubKey, len(remotes))
	var subWg sync.WaitGroup
	subWg.Add(len(remotes))
	for i, e := range remotes {
		subPKs[i] = e.pk
		go func(idx int, hyperPK cipher.PubKey, api visorapi.API) {
			defer subWg.Done()
			done := make(chan []visorapi.HVVisorEntry, 1)
			go func() {
				sub, err := api.HVListVisors()
				if err != nil {
					// Log it, since the usual cause is a remote that does not run as a hypervisor.
					log.WithError(err).WithField("pk", hyperPK.String()).
						Debug("HVListVisors: sub-hypervisor query failed (likely not a hypervisor)")
					done <- nil
					return
				}
				done <- sub
			}()
			select {
			case sub := <-done:
				subResults[idx] = sub
			case <-time.After(10 * time.Second):
				log.WithField("pk", hyperPK.String()).Warn("HVListVisors: sub-hypervisor query timed out")
			}
		}(i, e.pk, e.conn.API)
	}
	subWg.Wait()
	for idx, sub := range subResults {
		hyperPK := subPKs[idx]
		for _, entry := range sub {
			if seen[entry.PK] {
				continue
			}
			seen[entry.PK] = true
			entry.Local = false
			pk := hyperPK
			entry.ProxiedVia = &pk
			results = append(results, entry)
		}
	}

	// Final stable sort across direct and sub-hypervisor entries.
	sortHVVisorEntries(results, localEntry.PublicIP)

	return results, nil
}

// hvVisorEntryFor queries one visor's Summary with a 10s timeout. On failure it uses the
// cache, marked offline with the error, so lists stay useful after a fleet restart.
func hvVisorEntryFor(hv *Hypervisor, pk cipher.PubKey, api visorapi.API, log *logging.Logger, tag string) visorapi.HVVisorEntry {
	type sumResult struct {
		summary *visorapi.Summary
		err     error
	}
	// Buffered so a late Summary never blocks, and no struct is shared with the timeout path.
	sumCh := make(chan sumResult, 1)
	go func() {
		summary, err := api.Summary()
		sumCh <- sumResult{summary, err}
	}()

	entry := visorapi.HVVisorEntry{PK: pk}
	select {
	case r := <-sumCh:
		if r.err == nil && r.summary != nil {
			// Online ONLY when we actually got a Summary back —
			// hardcoded Online=true previously rendered ghost rows.
			entry.Online = true
			entry.State = alerts.StateOnline
			populateEntryFromSummary(&entry, r.summary)
			now := time.Now().UTC()
			entry.LastSeenAt = &now
			cached := *r.summary
			hv.summaryCacheMx.Lock()
			hv.summaryCache[pk] = cachedSummary{sum: &cached, seenAt: now}
			hv.summaryCacheMx.Unlock()
			return entry
		}
		if r.err != nil {
			entry.Error = r.err.Error()
		}
	case <-time.After(10 * time.Second):
		entry.Error = "timeout (10s)"
		log.WithField("pk", pk.String()).Warnf("%s: visor query timed out", tag)
	}

	// Failure path: surface the last known state from the cache, offline and
	// age-stamped, instead of a bare error row.
	hv.summaryCacheMx.RLock()
	cached, ok := hv.summaryCache[pk]
	hv.summaryCacheMx.RUnlock()
	if ok && cached.sum != nil {
		populateEntryFromSummary(&entry, cached.sum)
		seen := cached.seenAt
		entry.LastSeenAt = &seen
		entry.Error = entry.Error + " (cached " + time.Since(cached.seenAt).Truncate(time.Second).String() + " ago)"
	}
	// The failed call alone does not decide the state, visorState does.
	entry.State = hv.visorState(pk, time.Now())
	entry.Online = entry.State == alerts.StateOnline
	return entry
}

// HVListVisorsTree returns this hypervisor and its direct sub-hypervisors, one level deep,
// each with its direct visors. A visor under two appears in both.
func (v *Visor) HVListVisorsTree() (*visorapi.HVVisorTree, error) {
	if v.hvInstance == nil {
		return nil, fmt.Errorf("hypervisor not running")
	}
	if !v.hvInstance.Enabled() {
		return nil, fmt.Errorf("hypervisor not enabled")
	}

	localPK := v.conf.PK
	localVisors, err := v.HVListDirectVisors()
	if err != nil {
		return nil, err
	}

	sections := []visorapi.HVVisorTreeNode{
		{
			HypervisorPK: localPK,
			ViaChain:     nil,
			Visors:       localVisors,
		},
	}

	hv := v.hvInstance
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

	log := logging.MustGetLogger("hv_list_visors_tree")

	// Query all remotes in parallel. Only those that answer are hypervisors and get a section.
	type subResult struct {
		hyperPK cipher.PubKey
		visors  []visorapi.HVVisorEntry
		err     error
	}
	results := make([]subResult, len(remotes))
	var wg sync.WaitGroup
	wg.Add(len(remotes))
	for i, e := range remotes {
		go func(idx int, hyperPK cipher.PubKey, api visorapi.API) {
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
				results[idx] = subResult{hyperPK, r.vs, r.err}
			case <-time.After(10 * time.Second):
				log.WithField("pk", hyperPK.String()).Warn("HVListVisorsTree: sub-hypervisor query timed out")
				results[idx] = subResult{hyperPK, nil, fmt.Errorf("timeout")}
			}
		}(i, e.pk, e.conn.API)
	}
	wg.Wait()

	// Skip a sub-hypervisor with the local PK (mutual case), already in sections[0].
	rendered := map[cipher.PubKey]bool{localPK: true}
	for _, r := range results {
		if rendered[r.hyperPK] {
			continue
		}
		if r.err != nil {
			// Show failed sub-hypervisors as sections, but skip remotes that are not hypervisors.
			if isNotHypervisorErr(r.err) {
				log.WithError(r.err).WithField("pk", r.hyperPK.String()).
					Debug("HVListVisorsTree: skipping non-hypervisor remote")
				continue
			}
			rendered[r.hyperPK] = true
			sections = append(sections, visorapi.HVVisorTreeNode{
				HypervisorPK: r.hyperPK,
				ViaChain:     []cipher.PubKey{localPK},
				SubError:     r.err.Error(),
			})
			continue
		}
		rendered[r.hyperPK] = true
		sections = append(sections, visorapi.HVVisorTreeNode{
			HypervisorPK: r.hyperPK,
			ViaChain:     []cipher.PubKey{localPK},
			Visors:       r.visors,
		})
	}

	// Keep sections[0] (local) on top and order the rest by LAN adjacency, then PK.
	var localPublicIP string
	for _, e := range sections[0].Visors {
		if e.Local {
			localPublicIP = e.PublicIP
			break
		}
	}
	for i := range sections {
		sortHVVisorEntries(sections[i].Visors, localPublicIP)
	}
	if len(sections) > 1 {
		// Take public IPs from the local section. Unknown sub-hypervisors sort by PK alone.
		pubIPByPK := make(map[cipher.PubKey]string, len(sections[0].Visors))
		for _, e := range sections[0].Visors {
			if e.PublicIP != "" {
				pubIPByPK[e.PK] = e.PublicIP
			}
		}
		sectionBucket := func(s *visorapi.HVVisorTreeNode) int {
			pip, ok := pubIPByPK[s.HypervisorPK]
			switch {
			case !ok:
				return 2
			case localPublicIP != "" && pip == localPublicIP:
				return 0
			default:
				return 1
			}
		}
		subs := sections[1:]
		sort.SliceStable(subs, func(i, j int) bool {
			bi, bj := sectionBucket(&subs[i]), sectionBucket(&subs[j])
			if bi != bj {
				return bi < bj
			}
			return subs[i].HypervisorPK.Hex() < subs[j].HypervisorPK.Hex()
		})
	}

	return &visorapi.HVVisorTree{Sections: sections}, nil
}

// isNotHypervisorErr matches "not running", "not enabled" and MissingMethod from older
// binaries (before #2633), so such remotes are skipped quietly.
func isNotHypervisorErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	if s == "hypervisor not running" || s == "hypervisor not enabled" {
		return true
	}
	return rpcutil.MethodMissing(err)
}

// HVVisorSummary returns detailed info about a specific remote visor.
func (v *Visor) HVVisorSummary(pk cipher.PubKey) (*visorapi.Summary, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		if direct == visorapi.API(v) {
			return v.Summary()
		}
		return direct.Summary()
	}
	return sub.HVVisorSummary(pk)
}

// hvDispatch returns direct for a local or connected pk (plain methods), or sub for one
// behind a sub-hypervisor (HV methods). 10s timeouts stop mutual-pair recursion.
func (v *Visor) hvDispatch(pk cipher.PubKey) (direct visorapi.API, sub visorapi.API, err error) {
	if v.hvInstance == nil {
		return nil, nil, fmt.Errorf("hypervisor not running")
	}
	if pk == v.conf.PK {
		return v, nil, nil
	}
	if conn, ok := v.hvInstance.visorConn(pk); ok {
		return conn.API, nil, nil
	}
	// Walk sub-hypervisors looking for pk.
	v.hvInstance.mu.RLock()
	type remote struct {
		pk   cipher.PubKey
		conn Conn
	}
	remotes := make([]remote, 0, len(v.hvInstance.remoteVisors))
	for rpk, c := range v.hvInstance.remoteVisors {
		remotes = append(remotes, remote{rpk, c})
	}
	v.hvInstance.mu.RUnlock()

	for _, e := range remotes {
		listDone := make(chan []visorapi.HVVisorEntry, 1)
		go func(api visorapi.API) {
			out, err := api.HVListVisors()
			if err != nil {
				listDone <- nil
				return
			}
			listDone <- out
		}(e.conn.API)
		select {
		case sub := <-listDone:
			for _, entry := range sub {
				if entry.PK == pk {
					return nil, e.conn.API, nil
				}
			}
		case <-time.After(10 * time.Second):
			// Skip this sub-hypervisor; it's slow or in a cycle.
		}
	}
	return nil, nil, fmt.Errorf("visor %s not reachable", pk.String())
}

// HVStartApp starts an app on the visor identified by pk.
func (v *Visor) HVStartApp(pk cipher.PubKey, appName string) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.StartApp(appName)
	}
	return sub.HVStartApp(pk, appName)
}

// HVStopApp stops an app on the visor identified by pk.
func (v *Visor) HVStopApp(pk cipher.PubKey, appName string) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.StopApp(appName)
	}
	return sub.HVStopApp(pk, appName)
}

// HVAppCatalog lists the apps the visor identified by pk can run.
func (v *Visor) HVAppCatalog(pk cipher.PubKey) ([]visorapi.CatalogEntry, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.AppCatalog()
	}
	return sub.HVAppCatalog(pk)
}

// HVAddApp adds an app entry to the visor identified by pk.
func (v *Visor) HVAddApp(pk cipher.PubKey, appName, binaryName string) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.AddApp(appName, binaryName)
	}
	return sub.HVAddApp(pk, appName, binaryName)
}

// HVSetMinHops sets the routing min_hops on the visor identified by pk.
func (v *Visor) HVSetMinHops(pk cipher.PubKey, hops uint16) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.SetMinHops(hops)
	}
	return sub.HVSetMinHops(pk, hops)
}

// HVSetRewardAddress sets the reward address on the visor identified by pk.
// Returns the resulting config string from the visor.
func (v *Visor) HVSetRewardAddress(pk cipher.PubKey, addr string) (string, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return "", err
	}
	if direct != nil {
		return direct.SetRewardAddress(addr)
	}
	return sub.HVSetRewardAddress(pk, addr)
}

// HVRemoveTransport deletes a transport on the visor identified by pk.
func (v *Visor) HVRemoveTransport(pk cipher.PubKey, tid uuid.UUID) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.RemoveTransport(tid)
	}
	return sub.HVRemoveTransport(pk, tid)
}

// HVRemoveRoutingRule deletes a routing rule on the visor identified by pk.
func (v *Visor) HVRemoveRoutingRule(pk cipher.PubKey, key routing.RouteID) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.RemoveRoutingRule(key)
	}
	return sub.HVRemoveRoutingRule(pk, key)
}

// HVAddTransport creates a new transport on the visor identified by pk.
func (v *Visor) HVAddTransport(pk, remote cipher.PubKey, tpType, label string, timeout time.Duration) (*visorapi.TransportSummary, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if label == "" {
		label = string(transport.LabelUser)
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if direct != nil {
		return direct.AddTransport(remote, tpType, timeout, label, false, false)
	}
	return sub.HVAddTransport(pk, remote, tpType, label, timeout)
}

// HVSetPublicAutoconnect toggles public_autoconnect on the visor identified by pk.
func (v *Visor) HVSetPublicAutoconnect(pk cipher.PubKey, enable bool) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.SetPublicAutoconnect(enable)
	}
	return sub.HVSetPublicAutoconnect(pk, enable)
}

// HVSetCalculateRoutes toggles calculate_routes on the visor identified by pk.
func (v *Visor) HVSetCalculateRoutes(pk cipher.PubKey, enable bool) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.SetCalculateRoutes(enable)
	}
	return sub.HVSetCalculateRoutes(pk, enable)
}

// HVReload reloads the visor identified by pk.
func (v *Visor) HVReload(pk cipher.PubKey) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.Reload()
	}
	return sub.HVReload(pk)
}

// HVShutdown shuts down the visor identified by pk.
func (v *Visor) HVShutdown(pk cipher.PubKey) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.Shutdown()
	}
	return sub.HVShutdown(pk)
}

// HVServiceHealth returns deployment service health entries for the visor identified by pk.
func (v *Visor) HVServiceHealth(pk cipher.PubKey) ([]visorapi.ServiceHealthEntry, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.ServiceHealth()
	}
	return sub.HVServiceHealth(pk)
}

// HVHostStats returns the host stats of the visor identified by pk.
func (v *Visor) HVHostStats(pk cipher.PubKey) (*visorapi.HostStatsInfo, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.HostStats()
	}
	return sub.HVHostStats(pk)
}

// HVDmsgSessions returns pk's dmsg sessions, local or through the hypervisor proxy.
func (v *Visor) HVDmsgSessions(pk cipher.PubKey) (*visorapi.DmsgClientSessions, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.DmsgSessions()
	}
	return sub.HVDmsgSessions(pk)
}

// HVDmsgConnectAll triggers a one-shot connect-all on the visor identified by pk.
func (v *Visor) HVDmsgConnectAll(pk cipher.PubKey) (*visorapi.DmsgConnectAllResult, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.DmsgConnectAll()
	}
	return sub.HVDmsgConnectAll(pk)
}

// HVSetDmsgSessionsCount persists the dmsg sessions_count and triggers connect-all on the visor identified by pk.
func (v *Visor) HVSetDmsgSessionsCount(pk cipher.PubKey, count int) (*visorapi.DmsgConnectAllResult, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.SetDmsgSessionsCount(count)
	}
	return sub.HVSetDmsgSessionsCount(pk, count)
}

// HVLogsSince returns app logs since the given timestamp on the visor identified by pk.
func (v *Visor) HVLogsSince(pk cipher.PubKey, since time.Time, appName string) ([]string, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.LogsSince(since, appName)
	}
	return sub.HVLogsSince(pk, since, appName)
}

// HVSetAutoStart toggles autostart for an app on the visor identified by pk.
func (v *Visor) HVSetAutoStart(pk cipher.PubKey, appName string, autostart bool) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.SetAutoStart(appName, autostart)
	}
	return sub.HVSetAutoStart(pk, appName, autostart)
}

// HVEmbeddedProxies returns embedded resolving proxy status on the visor identified by pk.
func (v *Visor) HVEmbeddedProxies(pk cipher.PubKey) (*visorapi.EmbeddedProxiesStatus, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.EmbeddedProxies()
	}
	return sub.HVEmbeddedProxies(pk)
}

// HVSetEmbeddedProxyEnabled enables/disables an embedded proxy ("dmsg" or "skynet") on the visor identified by pk.
func (v *Visor) HVSetEmbeddedProxyEnabled(pk cipher.PubKey, kind string, enable bool) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.SetEmbeddedProxyEnabled(kind, enable)
	}
	return sub.HVSetEmbeddedProxyEnabled(pk, kind, enable)
}

// HVSetEmbeddedProxyUpstream sets the SOCKS5 upstream for an embedded proxy on the visor identified by pk.
func (v *Visor) HVSetEmbeddedProxyUpstream(pk cipher.PubKey, kind, addr string) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.SetEmbeddedProxyUpstream(kind, addr)
	}
	return sub.HVSetEmbeddedProxyUpstream(pk, kind, addr)
}

// HVListTCPPorts returns the registered skynet TCP ports on the visor identified by pk.
func (v *Visor) HVListTCPPorts(pk cipher.PubKey) ([]int, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.ListTCPPorts()
	}
	return sub.HVListTCPPorts(pk)
}

// HVRegisterTCPPort registers a skynet TCP port on the visor identified by pk.
func (v *Visor) HVRegisterTCPPort(pk cipher.PubKey, port int) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.RegisterTCPPort(port)
	}
	return sub.HVRegisterTCPPort(pk, port)
}

// HVDeregisterTCPPort deregisters a skynet TCP port on the visor identified by pk.
func (v *Visor) HVDeregisterTCPPort(pk cipher.PubKey, port int) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.DeregisterTCPPort(port)
	}
	return sub.HVDeregisterTCPPort(pk, port)
}

// HVListForwardedPorts returns the configured forwarded ports on the visor identified by pk.
func (v *Visor) HVListForwardedPorts(pk cipher.PubKey) ([]visorapi.ForwardedPort, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return nil, err
	}
	if direct != nil {
		return direct.ListForwardedPorts()
	}
	return sub.HVListForwardedPorts(pk)
}

// HVRegisterForwardedPort registers a forwarded port on the visor identified by pk.
func (v *Visor) HVRegisterForwardedPort(pk cipher.PubKey, p visorapi.ForwardedPort) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.RegisterForwardedPort(p)
	}
	return sub.HVRegisterForwardedPort(pk, p)
}

// HVUpdateForwardedPort updates a forwarded port on the visor identified by pk.
func (v *Visor) HVUpdateForwardedPort(pk cipher.PubKey, p visorapi.ForwardedPort) error {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return err
	}
	if direct != nil {
		return direct.UpdateForwardedPort(p)
	}
	return sub.HVUpdateForwardedPort(pk, p)
}

// HVSetSingleRewardAddress sets a single reward address, with the opt-in, on the visor identified by pk.
func (v *Visor) HVSetSingleRewardAddress(pk cipher.PubKey, addr string) (string, error) {
	direct, sub, err := v.hvDispatch(pk)
	if err != nil {
		return "", err
	}
	if direct != nil {
		return direct.SetSingleRewardAddress(addr)
	}
	return sub.HVSetSingleRewardAddress(pk, addr)
}
