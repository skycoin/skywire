// Package integration_test provides end-to-end tests for all skywire services.
//
//go:build !no_ci

package integration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
)

// DMSG discovery PKs for services — mirrors services-config.json test entries.
// Used to check service reachability over DMSG and list their DMSG sessions.
const (
	// setupNodePK is the route setup-node's DMSG public key in the test deployment.
	// This is the same PK listed in route_setup_nodes in services-config.json.
	setupNodePK = "02603d53d49b6575a0b8cee05b70dd23c86e42cd6cba99af769d61a6196ea2bcb1"
	// transportSetupPK is the test deployment's transport setup-node key, as listed in
	// transport_setup in services-config.json and each visor config.
	transportSetupPK = "0277dda8a284d43b4d5ee2a4152771e76131e9437c47be5d8e835aafe02c45a9ae"
	// tpdPK, arPK, rfPK and sdPK are the keys that TPD, AR, route-finder and SD run under
	// inside visor-s, each on dmsg port 80.
	tpdPK = "032edaa87383c6987eb5037fcf7281745e7db142c65a4f537589fe44d6b07c16a8"
	arPK  = "0283c63541f61e21f3b490feb1f20c9b69e2ecea691268c243339c0dc7d1b553d7"
	rfPK  = "0206f60cafeb0d1ab58dd8aba5a36daa707497642280c91a1043860141e23f5a66"
	sdPK  = "028d2b274019b46e8ac68b1c147cf7ef2cdf799f0271d252efe87a73bdc847b83e"
)

// DiagContext holds what a DiagnoseNetwork pass needs. A failing operation is retried
// only if the diagnosis changed, instead of looping blindly.
type DiagContext struct {
	Label    string   // short label for the retry attempt
	Src, Dst string   // source / destination visor hostnames (optional)
	Visors   []string // full list of visors to diagnose (defaults to env.visorNames if nil)
}

// DiagnoseNetwork logs containers, DMSG entries, transports, rules and service health.
// It never panics, and returns whether the network looks healthy enough to retry.
func (env *TestEnv) DiagnoseNetwork(ctx DiagContext) (healthy bool) {
	label := ctx.Label
	if label == "" {
		label = "network_diagnosis"
	}

	env.logger.Infof("========== DIAGNOSTIC PASS: %s ==========", label)
	defer env.logger.Infof("========== END DIAGNOSTIC PASS: %s ==========", label)

	visors := ctx.Visors
	if len(visors) == 0 {
		for _, v := range env.visorNames {
			visors = append(visors, strings.TrimPrefix(v, "/"))
		}
	}

	// 1. Container health check.
	containersHealthy := env.checkAllContainersRunning()

	// 2. Visor DMSG discovery entries.
	dmsgEntriesOK := true
	for _, v := range visors {
		if !env.checkVisorDmsgEntry(v) {
			dmsgEntriesOK = false
		}
	}

	// 3. Visor transports (local vs TPD vs TPS remote view).
	for _, v := range visors {
		env.checkVisorTransports(v)
	}

	// 4. Visor routing rules.
	for _, v := range visors {
		env.checkVisorRoutingRules(v)
	}

	// 5. Visor-self DMSG /health (each visor fetches its own /health via its own dmsg client).
	visorDmsgHealthy := true
	for _, v := range visors {
		if !env.checkVisorSelfHealthOverDmsg(v) {
			visorDmsgHealthy = false
		}
	}

	// 6. Services reachable over DMSG.
	servicesDmsgHealthy := env.checkServicesDmsgHealth()

	// 7. Route setup-node status.
	rsnHealthy := env.checkRouteSetupNode()

	// 8. Transport setup-node status.
	tpsHealthy := env.checkTransportSetupNode()

	// 9. Route finder (if src/dst provided).
	if ctx.Src != "" && ctx.Dst != "" {
		env.DumpRouteFinderState(ctx.Src, ctx.Dst)
	}

	healthy = containersHealthy && dmsgEntriesOK && visorDmsgHealthy && servicesDmsgHealthy && rsnHealthy && tpsHealthy
	if healthy {
		env.logger.Infof("[%s] diagnosis: network appears healthy", label)
	} else {
		env.logger.Warnf("[%s] diagnosis: network has issues — see above", label)
	}
	return healthy
}

// checkAllContainersRunning returns false if any service or visor container is dead or
// has restarted since startup.
func (env *TestEnv) checkAllContainersRunning() bool {
	// Refresh container state
	containers, err := env.cli.ContainerList(env.ctx, container.ListOptions{All: true})
	if err != nil {
		env.logger.Warnf("checkAllContainersRunning: %v", err)
		return false
	}

	healthy := true
	for _, c := range containers {
		name := strings.TrimPrefix(c.Names[0], "/")
		// Skip anything that isn't a visor or service we care about.
		if !env.isRelevantContainer(name) {
			continue
		}
		if c.State != "running" {
			env.logger.Warnf("CONTAINER UNHEALTHY: %s state=%s status=%s", name, c.State, c.Status)
			env.logContainerTail(name, 50)
			healthy = false
			continue
		}
		// Detect restarts via RestartCount
		inspect, err := env.cli.ContainerInspect(env.ctx, c.ID)
		if err == nil && inspect.RestartCount > 0 {
			env.logger.Warnf("CONTAINER RESTARTED: %s RestartCount=%d", name, inspect.RestartCount)
			healthy = false
		}
	}
	return healthy
}

func (env *TestEnv) isRelevantContainer(name string) bool {
	for _, svc := range env.serviceNames {
		if strings.TrimPrefix(svc, "/") == name {
			return true
		}
	}
	for _, v := range env.visorNames {
		if strings.TrimPrefix(v, "/") == name {
			return true
		}
	}
	return false
}

// checkVisorDmsgEntry logs the visor's DMSG discovery entry. It returns false if the
// entry is missing or has no delegated servers.
func (env *TestEnv) checkVisorDmsgEntry(visor string) bool {
	pk, ok := env.visorPKs[visor]
	if !ok {
		env.logger.Warnf("checkVisorDmsgEntry: no PK for visor %s", visor)
		return false
	}

	cmd := fmt.Sprintf("curl -s %s/dmsg-discovery/entry/%s", dmsgDiscoveryURL, pk)

	type dmsgClient struct {
		DelegatedServers []string `json:"delegated_servers"`
	}
	type dmsgEntry struct {
		Static    string      `json:"static"`
		Client    *dmsgClient `json:"client,omitempty"`
		Timestamp int64       `json:"timestamp"`
	}
	var entry dmsgEntry

	result, err := env.execResult(cmd)
	if err != nil {
		env.logger.Warnf("VISOR DMSG ENTRY [%s]: discovery query failed: %v", visor, err)
		return false
	}
	if err := json.Unmarshal([]byte(result.Stdout()), &entry); err != nil {
		env.logger.Warnf("VISOR DMSG ENTRY [%s]: discovery entry not parseable: %v", visor, err)
		return false
	}
	if entry.Client == nil {
		env.logger.Warnf("VISOR DMSG ENTRY [%s]: no client entry in discovery", visor)
		return false
	}
	delegated := entry.Client.DelegatedServers
	// Timestamp is nanoseconds since epoch — pass as the nsec arg, not sec.
	age := time.Since(time.Unix(0, entry.Timestamp)).Round(time.Second)
	env.logger.Infof("VISOR DMSG ENTRY [%s]: %d delegated servers, entry age %v", visor, len(delegated), age)
	for i, srv := range delegated {
		env.logger.Infof("   [%d] %s", i, truncatePK(srv))
	}
	return len(delegated) > 0
}

// checkVisorTransports compares the visor's own transport list with the views of
// transport-discovery and the transport setup-node.
func (env *TestEnv) checkVisorTransports(visor string) {
	tps, err := env.VisorTpLs(visor)
	if err != nil {
		env.logger.Warnf("VISOR TRANSPORTS [%s]: local tp list failed: %v", visor, err)
		return
	}
	env.logger.Infof("VISOR TRANSPORTS [%s]: %d local transports", visor, len(tps))
	localIDs := make(map[string]bool)
	for _, tp := range tps {
		localIDs[tp.ID.String()] = true
		env.logger.Infof("   local: id=%s type=%s remote=%s", truncateID(tp.ID.String()), tp.Type, truncatePK(tp.Remote.Hex()))
	}

	pk, ok := env.visorPKs[visor]
	if !ok {
		return
	}
	tpdEntries, err := env.QueryTPDByPK(pk)
	if err != nil {
		env.logger.Warnf("VISOR TRANSPORTS [%s]: TPD query failed: %v", visor, err)
	} else {
		env.logger.Infof("VISOR TRANSPORTS [%s]: %d TPD entries", visor, len(tpdEntries))
		tpdIDs := make(map[string]bool)
		for _, e := range tpdEntries {
			tpdIDs[e.ID] = true
			env.logger.Infof("   tpd:   id=%s type=%s edges=%s,%s", truncateID(e.ID), e.Type, truncatePK(e.Edge1), truncatePK(e.Edge2))
		}

		// Diff local vs TPD.
		for id := range localIDs {
			if !tpdIDs[id] {
				env.logger.Warnf("VISOR TRANSPORTS [%s]: local TP %s NOT registered in TPD", visor, truncateID(id))
			}
		}
		for id := range tpdIDs {
			if !localIDs[id] {
				env.logger.Warnf("VISOR TRANSPORTS [%s]: TPD entry %s NOT present locally (stale?)", visor, truncateID(id))
			}
		}
	}

	// Ask the transport setup-node over DMSG, which shows what an external observer sees,
	// independent of the local RPC and TPD's cache.
	env.checkVisorTransportsViaTPS(visor, pk, localIDs)
}

// checkVisorTransportsViaTPS queries transports with `skywire cli tp --remote`. The
// output matches []remoteResult in cmd/skywire-cli/commands/tp/tp.go.
func (env *TestEnv) checkVisorTransportsViaTPS(visor, pk string, localIDs map[string]bool) {
	cmd := fmt.Sprintf("/release/skywire cli tp --remote %s --json", pk)
	type remoteTP struct {
		ID     string `json:"id"`
		Type   string `json:"type"`
		Remote string `json:"remote"`
	}
	type remoteResult struct {
		TargetPK   string     `json:"TargetPK"`
		Transports []remoteTP `json:"Transports"`
		Error      string     `json:"Error"`
	}
	var results []remoteResult
	if err := env.ExecJSON(cmd, &results); err != nil {
		env.logger.Warnf("VISOR TRANSPORTS [%s]: TPS remote query failed: %v", visor, err)
		return
	}
	if len(results) == 0 {
		env.logger.Warnf("VISOR TRANSPORTS [%s]: TPS remote query returned no results", visor)
		return
	}
	res := results[0]
	if res.Error != "" {
		env.logger.Warnf("VISOR TRANSPORTS [%s]: TPS remote query for target reported error: %s", visor, res.Error)
		return
	}
	env.logger.Infof("VISOR TRANSPORTS [%s]: %d transports via TPS remote query", visor, len(res.Transports))
	tpsIDs := make(map[string]bool)
	for _, tp := range res.Transports {
		tpsIDs[tp.ID] = true
		env.logger.Infof("   tps:   id=%s type=%s remote=%s", truncateID(tp.ID), tp.Type, truncatePK(tp.Remote))
	}
	// Diff local vs TPS remote view.
	for id := range localIDs {
		if !tpsIDs[id] {
			env.logger.Warnf("VISOR TRANSPORTS [%s]: local TP %s NOT visible via TPS (visor unreachable from TPS?)", visor, truncateID(id))
		}
	}
	for id := range tpsIDs {
		if !localIDs[id] {
			env.logger.Warnf("VISOR TRANSPORTS [%s]: TPS view has extra TP %s (stale local?)", visor, truncateID(id))
		}
	}
}

// checkVisorRoutingRules lists the current routing rules on a visor.
func (env *TestEnv) checkVisorRoutingRules(visor string) {
	rules, err := env.VisorRouteLsRules(visor)
	if err != nil {
		env.logger.Warnf("VISOR ROUTING RULES [%s]: list failed: %v", visor, err)
		return
	}
	env.logger.Infof("VISOR ROUTING RULES [%s]: %d rules", visor, len(rules))
	for i, r := range rules {
		// Dump the raw struct; exact fields vary.
		b, _ := json.Marshal(r) //nolint:errcheck
		if len(b) > 300 {
			b = b[:300]
		}
		env.logger.Infof("   [%d] %s", i, string(b))
	}
}

// checkVisorSelfHealthOverDmsg reaches the visor's /health with its own DMSG client,
// which is the cleanest test of a working DMSG session.
func (env *TestEnv) checkVisorSelfHealthOverDmsg(visor string) bool {
	pk, ok := env.visorPKs[visor]
	if !ok {
		return false
	}
	dmsgURL := fmt.Sprintf("dmsg://%s:80/health", pk)
	cmd := fmt.Sprintf("/release/skywire cli --rpc %s:3435 dmsg curl -l fatal %s", visor, dmsgURL)
	out, err := env.Exec(cmd)
	if err != nil {
		env.logger.Warnf("VISOR SELF HEALTH [%s]: dmsg curl failed: %v", visor, err)
		return false
	}
	if !strings.Contains(out, "build_info") && !strings.Contains(out, "started_at") {
		env.logger.Warnf("VISOR SELF HEALTH [%s]: unexpected response: %.200s", visor, out)
		return false
	}
	env.logger.Infof("VISOR SELF HEALTH [%s]: OK (dmsg://%s:80/health reachable)", visor, truncatePK(pk))
	return true
}

// checkServicesDmsgHealth checks TPD, AR and RF over DMSG, in parallel so that one slow
// service does not hold up the whole pass.
func (env *TestEnv) checkServicesDmsgHealth() bool {
	services := []struct {
		name, pk string
	}{
		{"transport-discovery", tpdPK},
		{"address-resolver", arPK},
		{"route-finder", rfPK},
	}
	type result struct {
		name    string
		out     string
		err     error
		healthy bool
	}
	results := make(chan result, len(services))
	for _, svc := range services {
		go func(name, pk string) {
			dmsgURL := fmt.Sprintf("dmsg://%s:80/health", pk)
			// Route through visor-a's dmsg client. A standalone client cannot bootstrap discovery in
			// this dmsg-only deployment.
			cmd := fmt.Sprintf("/release/skywire cli --rpc %s:3435 dmsg curl -l fatal %s", visorA, dmsgURL)
			out, err := env.Exec(cmd)
			healthy := err == nil && strings.Contains(out, "build_info")
			results <- result{name: name, out: out, err: err, healthy: healthy}
		}(svc.name, svc.pk)
	}
	healthy := true
	for range services {
		r := <-results
		if !r.healthy {
			env.logger.Warnf("SERVICE DMSG HEALTH [%s]: not reachable: err=%v out=%.120s", r.name, r.err, r.out)
			healthy = false
			continue
		}
		env.logger.Infof("SERVICE DMSG HEALTH [%s]: OK", r.name)
	}
	return healthy
}

// checkRouteSetupNode verifies the route setup-node is registered in DMSG
// discovery and its /health endpoint is reachable.
func (env *TestEnv) checkRouteSetupNode() bool {
	return env.checkDmsgServiceNode("RSN", setupNodePK)
}

// checkTransportSetupNode verifies the transport setup-node is registered in
// DMSG discovery and its /health endpoint is reachable.
func (env *TestEnv) checkTransportSetupNode() bool {
	return env.checkDmsgServiceNode("TPS", transportSetupPK)
}

// checkDmsgServiceNode checks RSN and TPS. They serve no /health over DMSG, so a discovery
// entry with delegated servers is their health signal.
func (env *TestEnv) checkDmsgServiceNode(label, pk string) bool {
	cmd := fmt.Sprintf("curl -s %s/dmsg-discovery/entry/%s", dmsgDiscoveryURL, pk)

	type dmsgClient struct {
		DelegatedServers []string `json:"delegated_servers"`
	}
	type dmsgEntry struct {
		Static    string      `json:"static"`
		Client    *dmsgClient `json:"client,omitempty"`
		Timestamp int64       `json:"timestamp"`
	}
	var entry dmsgEntry

	result, err := env.execResult(cmd)
	if err != nil {
		env.logger.Warnf("%s DMSG ENTRY: discovery query failed: %v", label, err)
		return false
	}
	if err := json.Unmarshal([]byte(result.Stdout()), &entry); err != nil {
		env.logger.Warnf("%s DMSG ENTRY: discovery entry not parseable: %v", label, err)
		return false
	}
	if entry.Client == nil {
		env.logger.Warnf("%s DMSG ENTRY: no client entry in discovery", label)
		return false
	}
	delegated := entry.Client.DelegatedServers
	// Timestamp is nanoseconds — pass as the nsec arg, not sec.
	age := time.Since(time.Unix(0, entry.Timestamp)).Round(time.Second)
	env.logger.Infof("%s DMSG ENTRY: %d delegated servers, entry age %v", label, len(delegated), age)
	return len(delegated) > 0
}
