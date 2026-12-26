// Package visor pkg/visor/api_services.go c3-vis-core
// api_services.go contains service discovery, health, and configuration API methods.
package visor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/visor/visorcore"
)

// ServiceHealth probes services, DMSG servers, RSN and TPS nodes over the visor's own
// transport, in parallel. RSN and TPS health is their discovery entry.
func (v *Visor) ServiceHealth() ([]visorapi.ServiceHealthEntry, error) {
	// ---------- HTTP / DMSG services (ordered) ----------
	type svcURLs struct {
		httpURL, dmsgURL string
	}
	httpServices := []struct {
		name string
		urls svcURLs
	}{
		{"Config Service", svcURLs{v.confServiceHTTP(), v.confServiceDmsg()}},
		{"Transport Discovery", svcURLs{v.conf.Transport.Discovery, v.conf.Transport.DiscoveryDmsg}},
		{"DMSG Discovery", svcURLs{v.conf.Dmsg.Discovery, v.conf.Dmsg.DiscoveryDmsg}},
		{"Address Resolver", svcURLs{v.conf.Transport.AddressResolver, v.conf.Transport.AddressResolverDmsg}},
		{"Route Finder", svcURLs{v.conf.Routing.RouteFinder, v.conf.Routing.RouteFinderDmsg}},
		{"Service Discovery", svcURLs{v.conf.Launcher.ServiceDisc, v.conf.Launcher.ServiceDiscDmsg}},
	}
	// Probe over dmsg only, since plain HTTP is not supported. The dmsg URL may be in either the
	// "http" or the *_dmsg field.
	var dmsgClient *http.Client
	select {
	case <-v.dmsgHTTPReady:
		dmsgClient = v.dmsgHTTP
	default:
		// Not ready yet; services report N/A this poll.
	}

	httpResults := make([]visorapi.ServiceHealthEntry, len(httpServices))
	var wg sync.WaitGroup
	for i, svc := range httpServices {
		dmsgURL := svc.urls.dmsgURL
		if !strings.HasPrefix(dmsgURL, "dmsg://") {
			dmsgURL = svc.urls.httpURL
		}
		if !strings.HasPrefix(dmsgURL, "dmsg://") || dmsgClient == nil {
			httpResults[i] = visorapi.ServiceHealthEntry{Name: svc.name, Status: "N/A"}
			continue
		}
		wg.Add(1)
		go func(i int, name, url string) {
			defer wg.Done()
			httpResults[i] = doHealthProbe(dmsgClient, name, url, "dmsg")
		}(i, svc.name, dmsgURL)
	}
	wg.Wait()

	results := make([]visorapi.ServiceHealthEntry, 0, len(httpResults)+16)
	for _, e := range httpResults {
		if e.Name != "" {
			results = append(results, e)
		}
	}

	// Fetch each DMSG server's version with the same dmsg-HTTP client, which may be nil.
	if v.dmsgC != nil {
		results = append(results, v.dmsgServerHealth(dmsgClient)...)
	}

	return results, nil
}

// healthProbeTimeout bounds one /health probe, or a dead endpoint stalls all of
// ServiceHealth and `visor state` for the client's full timeout.
const healthProbeTimeout = 4 * time.Second

// doHealthProbe performs a single GET {baseURL}/health and populates a ServiceHealthEntry.
func doHealthProbe(client *http.Client, name, baseURL, transport string) visorapi.ServiceHealthEntry { //nolint:unparam
	entry := visorapi.ServiceHealthEntry{Name: name, URL: baseURL, Transport: transport}

	reqURL := strings.TrimSuffix(baseURL, "/") + "/health"
	ctx, cancel := context.WithTimeout(context.Background(), healthProbeTimeout)
	defer cancel()
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		entry.Status = "DOWN"
		entry.Error = err.Error()
		return entry
	}
	resp, err := client.Do(req) //nolint:gosec
	entry.LatencyMs = time.Since(start).Milliseconds()

	if err != nil {
		entry.Status = "DOWN"
		entry.Error = err.Error()
		return entry
	}
	body, _ := io.ReadAll(resp.Body) //nolint:errcheck,gosec
	resp.Body.Close()                //nolint:errcheck,gosec

	if resp.StatusCode != http.StatusOK {
		entry.Status = fmt.Sprintf("ERROR(%d)", resp.StatusCode)
		return entry
	}

	var health map[string]any
	if json.Unmarshal(body, &health) == nil {
		if bi, ok := health["build_info"].(map[string]any); ok {
			if ver, ok := bi["version"].(string); ok {
				entry.Version = ver
			}
		}
		if entry.Version == "" {
			if ver, ok := health["version"].(string); ok {
				entry.Version = ver
			}
		}
	}
	entry.Status = "OK"
	return entry
}

// confServiceHTTP returns the conf service HTTP URL from config, falling
// back to the embedded deployment default.
func (v *Visor) confServiceHTTP() string {
	if v.conf.ConfService != "" {
		return v.conf.ConfService
	}
	return deployment.ProdConf.Conf
}

func (v *Visor) confServiceDmsg() string {
	return visorcore.ResolveServices(v.conf).ConfDmsg
}

// dmsgServerHealth returns an entry per connected DMSG server, sorted by PK because latency
// order flips between polls.
func (v *Visor) dmsgServerHealth(httpClient *http.Client) []visorapi.ServiceHealthEntry {
	servers, err := v.DMSGServers()
	if err != nil || len(servers) == 0 {
		return nil
	}
	slices.SortFunc(servers, func(a, b visorapi.DMSGServerInfo) int {
		return cmp.Compare(a.PK.String(), b.PK.String())
	})

	// Map server PKs to ip:port from the all_servers cache for the UI's IP column.
	addrByPK := map[cipher.PubKey]string{}
	if v.dmsgServersCache != nil {
		for _, e := range v.dmsgServersCache.All() {
			if e != nil && e.Server != nil && e.Server.Address != "" {
				addrByPK[e.Static] = e.Server.Address
			}
		}
	}

	out := make([]visorapi.ServiceHealthEntry, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		latStr := s.Latency.Milliseconds()
		out[i] = visorapi.ServiceHealthEntry{
			Name:      "DMSG Server",
			URL:       "dmsg://" + s.PK.String() + ":80",
			Status:    "OK",
			Transport: "dmsg",
			LatencyMs: latStr,
			IP:        addrByPK[s.PK],
		}
		// Use the discovery-routed client, not this server's own session, which cannot dial the
		// server's own PK.
		if httpClient != nil {
			wg.Add(1)
			go func(idx int, serverPK cipher.PubKey) {
				defer wg.Done()
				probe := doHealthProbe(httpClient, "DMSG Server", "dmsg://"+serverPK.String()+":80", "dmsg")
				if probe.Version != "" {
					out[idx].Version = probe.Version
				}
			}(i, s.PK)
		}
	}
	wg.Wait()
	return out
}

// serviceHop is one transport attempt for a service fetch: a base URL and
// whether it is reached over DMSG-HTTP or plain HTTP.
type serviceHop struct {
	baseURL string
}

// serviceFetchOrder returns the dmsg:// endpoints from either argument. Clearnet URLs are
// ignored.
func serviceFetchOrder(httpURL, dmsgURL string) []serviceHop {
	var order []serviceHop
	for _, u := range []string{dmsgURL, httpURL} {
		if strings.HasPrefix(u, "dmsg://") {
			order = append(order, serviceHop{baseURL: u})
		}
	}
	return order
}

// FetchServiceData fetches path from service (tpd, ut, sd, ar, rf, dmsgd), preferring dmsg,
// with plain HTTP only as fallback.
func (v *Visor) FetchServiceData(service, path string) ([]byte, error) {
	return v.fetchServiceDataCtx(context.Background(), service, path)
}

// svcFetchFreshFor is how long an SD list is served without asking again, and
// svcFetchStaleFor how long it is served when asking fails.
const (
	svcFetchFreshFor = time.Minute
	svcFetchStaleFor = time.Hour
)

// fetchServiceDataCtx is FetchServiceData with ctx. SD lists are cached with one fetch at a
// time, since phones ask on every screen open. Others are live.
func (v *Visor) fetchServiceDataCtx(ctx context.Context, service, path string) ([]byte, error) {
	if service != "sd" {
		return v.fetchServiceDataUncached(ctx, service, path)
	}
	return v.svcFetch.get(ctx, service+" "+path, func() ([]byte, error) {
		return v.fetchServiceDataUncached(ctx, service, path)
	})
}

func (v *Visor) fetchServiceDataUncached(ctx context.Context, service, path string) ([]byte, error) {
	var httpURL, dmsgURL string
	switch service {
	case "tpd":
		httpURL, dmsgURL = v.conf.Transport.Discovery, v.conf.Transport.DiscoveryDmsg
	case "sd":
		httpURL, dmsgURL = v.conf.Launcher.ServiceDisc, v.conf.Launcher.ServiceDiscDmsg
	case "ar":
		httpURL, dmsgURL = v.conf.Transport.AddressResolver, v.conf.Transport.AddressResolverDmsg
	case "rf":
		httpURL, dmsgURL = v.conf.Routing.RouteFinder, v.conf.Routing.RouteFinderDmsg
	case "dmsgd":
		httpURL = v.conf.Dmsg.Discovery
	default:
		return nil, fmt.Errorf("unknown service: %s (valid: tpd, ut, sd, ar, rf, dmsgd)", service)
	}

	order := serviceFetchOrder(httpURL, dmsgURL)
	if len(order) == 0 {
		return nil, fmt.Errorf("service %s not configured", service)
	}

	var lastErr error
	for _, hop := range order {
		url := strings.TrimSuffix(hop.baseURL, "/") + path
		body, err := v.fetchServiceDataDmsg(ctx, url)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break // the caller has gone; the next hop would only be asked for nobody
		}
	}
	return nil, lastErr
}

// fetchServiceDataDmsg performs a GET over DMSG-HTTP using the visor's
// authoritative dmsg client.
func (v *Visor) fetchServiceDataDmsg(ctx context.Context, url string) ([]byte, error) {
	resp, err := v.dmsgHTTPCtx(ctx, visorapi.DmsgHTTPRequest{URL: url, Method: http.MethodGet})
	if err != nil {
		return nil, fmt.Errorf("fetch %s over dmsg: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("service returned %d over dmsg: %s", resp.StatusCode, string(resp.Body))
	}
	return resp.Body, nil
}

// servicesFromDmsg is the dmsg-HTTP fallback to SD when the CXO snapshot is unavailable.
func (v *Visor) servicesFromDmsg(serviceType, version, country string) ([]servicedisc.Service, error) {
	sdURL := v.conf.Launcher.ServiceDiscDmsg
	if sdURL == "" {
		sdURL = v.conf.Launcher.ServiceDisc
	}
	if !strings.HasPrefix(sdURL, "dmsg://") {
		return nil, fmt.Errorf("service discovery is not a dmsg:// URL")
	}
	httpC, err := getHTTPClient(context.Background(), v, sdURL)
	if err != nil {
		return nil, err
	}
	log := logging.MustGetLogger("servicedisc")
	vLog := logging.NewMasterLogger()
	vLog.SetLevel(logging.InfoLevel)
	sdClient := servicedisc.NewClient(log, vLog, servicedisc.Config{
		Type:          serviceType,
		PK:            v.conf.PK,
		SK:            v.conf.SK,
		DiscAddr:      sdURL,
		DisplayNodeIP: v.conf.Launcher.DisplayNodeIP,
	}, httpC, "")
	return sdClient.Services(context.Background(), 0, version, country)
}

// servicesFromCXO reads the SD snapshot with optional filters. ok false means fall back to
// servicesFromDmsg.
func (v *Visor) servicesFromCXO(serviceType, version, country string) ([]servicedisc.Service, bool) {
	mgr := v.CXOSubMgr()
	if mgr == nil {
		return nil, false
	}
	mgr.AcquireFor(TabCLIServices)
	defer mgr.ReleaseFor(TabCLIServices)

	prefix := "services/" + serviceType + "/"
	var services []servicedisc.Service
	keep := func(svc servicedisc.Service) {
		if version != "" && svc.Version != version {
			return
		}
		if country != "" {
			if svc.Geo == nil || svc.Geo.Country != country {
				return
			}
		}
		services = append(services, svc)
	}
	mgr.Walk(FeedSDServices, prefix, func(path string, body []byte) bool {
		// Batched per-type leaf: services/<type>/all (a version-framed,
		// gzipped JSON []Service).
		if strings.HasSuffix(path, "/all") {
			for _, svc := range decodeServicesBatch(body) {
				keep(svc)
			}
			return true
		}
		// Legacy per-service leaf: services/<type>/<pk>/entry.
		if !strings.HasSuffix(path, "/entry") {
			return true
		}
		var svc servicedisc.Service
		if err := json.Unmarshal(body, &svc); err != nil {
			return true
		}
		keep(svc)
		return true
	})
	if len(services) == 0 {
		return nil, false
	}
	return services, true
}

// servicesBatchVersion must match the SD publisher. Other versions are skipped so the HTTP
// fallback is used.
const servicesBatchVersion = 1

// decodeServicesBatch decodes a batched leaf, returning nil on any framing, version or JSON
// error.
func decodeServicesBatch(body []byte) []servicedisc.Service {
	version, payload, ok := cxoutils.UnframeGzip(body)
	if !ok || version != servicesBatchVersion {
		return nil
	}
	var svcs []servicedisc.Service
	if err := json.Unmarshal(payload, &svcs); err != nil {
		return nil
	}
	return svcs
}

// VPNServers gets available public VPN servers — CXO snapshot first,
// HTTP service-discovery fallback.
func (v *Visor) VPNServers(version, country string) ([]servicedisc.Service, error) {
	if services, ok := v.servicesFromCXO(servicedisc.ServiceTypeVPN, version, country); ok {
		return services, nil
	}
	return v.servicesFromDmsg(servicedisc.ServiceTypeVPN, version, country)
}

// ProxyServers gets available proxy servers — CXO snapshot first,
// HTTP service-discovery fallback.
func (v *Visor) ProxyServers(version, country string) ([]servicedisc.Service, error) {
	if services, ok := v.servicesFromCXO(servicedisc.ServiceTypeProxy, version, country); ok {
		return services, nil
	}
	return v.servicesFromDmsg(servicedisc.ServiceTypeProxy, version, country)
}

// PublicVisors gets available public visors — CXO snapshot first,
// HTTP service-discovery fallback.
func (v *Visor) PublicVisors(version, country string) ([]servicedisc.Service, error) {
	if services, ok := v.servicesFromCXO(servicedisc.ServiceTypeVisor, version, country); ok {
		return services, nil
	}
	return v.servicesFromDmsg(servicedisc.ServiceTypeVisor, version, country)
}

// DeregisterService removes pks from SD. The visor's key must be whitelisted. serviceType is
// "vpn", "visor", "skysocks" or "proxy".
func (v *Visor) DeregisterService(pks []cipher.PubKey, serviceType string) error {
	if len(pks) == 0 {
		return fmt.Errorf("no public keys provided")
	}

	// Normalize service type
	sType := serviceType
	if sType == "proxy" {
		sType = "skysocks"
	}
	if sType != "vpn" && sType != "visor" && sType != "skysocks" {
		return fmt.Errorf("invalid service type %q: must be vpn, visor, or skysocks (proxy)", serviceType)
	}

	// The dmsg URL may be in either field: dmsg-only configs keep it in
	// service_discovery, legacy dual configs in service_discovery_dmsg.
	sdURL := v.conf.Launcher.ServiceDiscDmsg
	if !strings.HasPrefix(sdURL, "dmsg://") {
		sdURL = v.conf.Launcher.ServiceDisc
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Service discovery authorizes the caller by its dmsg or skynet key, so the
	// request goes through the visor's service client and carries no signature.
	client, err := getHTTPClient(ctx, v, sdURL)
	if err != nil {
		return fmt.Errorf("service discovery client: %w", err)
	}
	reqURL := fmt.Sprintf("%s/api/services/deregister/%s", sdURL, sType)

	pkStrings := make([]string, len(pks))
	for i, pk := range pks {
		pkStrings[i] = pk.Hex()
	}
	jsonData, err := json.Marshal(pkStrings)
	if err != nil {
		return fmt.Errorf("failed to marshal public keys: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, reqURL, bytes.NewReader(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	// Check response
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body) //nolint:errcheck
		return fmt.Errorf("server returned %d: %s", resp.StatusCode, string(body))
	}

	v.log.Infof("Successfully deregistered %d key(s) from service type %s", len(pks), sType)
	return nil
}

// remoteVisorKeys lists the connected remote visors. The hypervisor writes the
// map under its lock while they come and go.
func (v *Visor) remoteVisorKeys() []cipher.PubKey {
	if v.hvInstance != nil {
		v.hvInstance.mu.RLock()
		defer v.hvInstance.mu.RUnlock()
	}
	keys := make([]cipher.PubKey, 0, len(v.remoteVisors))
	for _, conn := range v.remoteVisors {
		keys = append(keys, conn.Addr.PK)
	}
	return keys
}

// RemoteVisors return list of connected remote visors
func (v *Visor) RemoteVisors() ([]string, error) {
	var visors []string
	for _, pk := range v.remoteVisorKeys() {
		visors = append(visors, pk.String())
	}
	return visors, nil
}

// ManagedVisors implements logserver.RelatedNodesProvider with the managed visor PKs, empty
// if not a hypervisor.
func (v *Visor) ManagedVisors() []cipher.PubKey {
	if v == nil || v.conf == nil || v.conf.Hypervisor == nil {
		return nil
	}
	out := v.remoteVisorKeys()
	slices.SortFunc(out, func(a, b cipher.PubKey) int {
		return cmp.Compare(a.Hex(), b.Hex())
	})
	return out
}

// ConfiguredHypervisors implements logserver.RelatedNodesProvider with v.conf.Hypervisors.
func (v *Visor) ConfiguredHypervisors() []cipher.PubKey {
	if v == nil || v.conf == nil {
		return nil
	}
	out := make([]cipher.PubKey, 0, len(v.conf.Hypervisors))
	out = append(out, v.conf.Hypervisors...)
	slices.SortFunc(out, func(a, b cipher.PubKey) int {
		return cmp.Compare(a.Hex(), b.Hex())
	})
	return out
}

// DmsgPtyExec runs a command on a remote visor through the embedded pty host. Visor RPC auth
// gates it here and the remote whitelist there.
func (v *Visor) DmsgPtyExec(args visorapi.DmsgPtyExecArgs) (*pty.CommandExecResult, error) {
	if v.dmsgPty == nil {
		return nil, fmt.Errorf("dmsgpty: not initialized on this visor")
	}
	if args.RemotePK.Null() {
		return nil, fmt.Errorf("dmsgpty: remote_pk required")
	}
	// Gate only exec on our own PK (Pty.AllowRPCExec, off), which gives any local RPC client a
	// shell. Remote exec is gated by the remote whitelist.
	if args.RemotePK == v.conf.PK && (v.conf.Pty == nil || !v.conf.Pty.AllowRPCExec) {
		return nil, fmt.Errorf("dmsgpty: RPC-initiated exec on this visor's OWN pk is disabled (local-privesc guard); set pty.allow_rpc_exec=true to allow self-exec. Remote targets are unaffected")
	}
	req := args.Req
	// Add a 15s dial budget to Req.TimeoutMS, as an unreachable target otherwise leaks a blocked
	// goroutine.
	const dialBudget = 15 * time.Second
	callTimeout := time.Duration(req.TimeoutMS)*time.Millisecond + dialBudget
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()

	// Scheme picks one dialer, such as "dmsg" when skynet's dial hangs. Empty keeps skynet first
	// with dmsg fallback.
	switch args.Scheme {
	case "":
		return v.dmsgPty.ExecRemote(ctx, args.RemotePK, args.RemotePort, &req)
	case "dmsg":
		if v.dmsgC == nil {
			return nil, fmt.Errorf("dmsgpty: dmsg scheme requested but dmsg client not initialized")
		}
		return v.dmsgPty.ExecRemoteVia(ctx, pty.NewDmsgDialer(v.dmsgC), args.RemotePK, args.RemotePort, &req)
	case "skynet":
		return v.dmsgPty.ExecRemoteVia(ctx, skywireDialer{ensureTransport: v.ensureDirectTransport}, args.RemotePK, args.RemotePort, &req)
	case "tcp":
		// A standalone pty host's own listener, reached as this visor so
		// its whitelist sees the visor's key. Plain TCP, not a transport.
		if args.Addr == "" {
			return nil, fmt.Errorf("dmsgpty: tcp scheme needs addr host:port")
		}
		return v.dmsgPty.ExecRemoteVia(ctx, pty.NewTCPDialer(args.Addr, v.conf.PK, v.conf.SK), args.RemotePK, args.RemotePort, &req)
	default:
		return nil, fmt.Errorf("dmsgpty: unknown scheme %q (want \"\", \"dmsg\", \"skynet\" or \"tcp\")", args.Scheme)
	}
}

// Ports return list of all ports used by visor services and apps
func (v *Visor) Ports() (map[string]visorapi.PortDetail, error) {
	ctx := context.Background()
	var ports = make(map[string]visorapi.PortDetail)

	// These sections may be absent in mobile configs, so do not panic on them.
	if v.conf.Hypervisor != nil {
		ports["hypervisor"] = visorapi.PortDetail{Port: addrPort(v.conf.Hypervisor.HTTPAddr), Type: "TCP"}
		if d := v.conf.Hypervisor.EffectiveDeskAddr(); d != "" {
			ports["hypervisor-desk"] = visorapi.PortDetail{Port: addrPort(d), Type: "TCP"}
		}
	}

	if v.conf.Pty != nil {
		ports["dmsg_pty"] = visorapi.PortDetail{Port: fmt.Sprint(v.conf.Pty.DmsgPort), Type: "DMSG"}
	}
	if v.conf.CLIAddr != "" {
		ports["cli_addr"] = visorapi.PortDetail{Port: addrPort(v.conf.CLIAddr), Type: "TCP"}
	}
	if v.conf.Launcher != nil {
		ports["proc_addr"] = visorapi.PortDetail{Port: addrPort(v.conf.Launcher.ServerAddr), Type: "TCP"}
	}
	if v.conf.STCP != nil {
		ports["stcp_addr"] = visorapi.PortDetail{Port: addrPort(v.conf.STCP.ListeningAddress), Type: "TCP"}
	}

	if v.arClient != nil {
		sudphPort := v.arClient.Addresses(ctx)
		if sudphPort != "" {
			ports["sudph"] = visorapi.PortDetail{Port: sudphPort, Type: "UDP"}
		}
	}
	if sc := v.stun.client.Load(); sc != nil {
		if sc.PublicIP != nil {
			ports["public_visor"] = visorapi.PortDetail{Port: fmt.Sprint(sc.PublicIP.Port()), Type: "TCP"}
		}
	}
	if v.dmsgC != nil {
		dmsgSessions := v.dmsgC.AllSessions()
		for i, session := range dmsgSessions {
			ports[fmt.Sprintf("dmsg_session_%d", i)] = visorapi.PortDetail{Port: addrPort(session.LocalTCPAddr().String()), Type: "TCP"}
		}

		dmsgStreams := v.dmsgC.AllStreams()
		for i, stream := range dmsgStreams {
			ports[fmt.Sprintf("dmsg_stream_%d", i)] = visorapi.PortDetail{Port: addrPort(stream.LocalAddr().String()), Type: "DMSG"}
		}
	}
	if v.procM != nil {
		apps, _ := v.Apps() //nolint:errcheck,gosec
		for _, app := range apps {
			port, err := v.procM.GetAppPort(app.Name)
			if err == nil {
				ports[app.Name] = visorapi.PortDetail{Port: fmt.Sprint(port), Type: "SKYNET"}

				switch app.Name {
				case "skysocks_client":
					ports["skysocks_client_addr"] = visorapi.PortDetail{Port: fmt.Sprint(strings.Split(skyenv.SkysocksClientAddr, ":")[1]), Type: "TCP"}
				case "skychat":
					ports["skychat_addr"] = visorapi.PortDetail{Port: fmt.Sprint(strings.Split(skyenv.SkychatAddr, ":")[1]), Type: "TCP"}
				}
			}
		}
	}
	return ports, nil
}

// addrPort returns the port part of a host:port address, or "" when the
// address has none — never panics on empty/portless input.
func addrPort(addr string) string {
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i+1:]
	}
	return ""
}

// SetPublicAutoconnect sets public_autoconnect config of visor
func (v *Visor) SetPublicAutoconnect(pAc bool) error {
	return v.conf.UpdatePublicAutoconnect(pAc)
}

// SetIsPublic sets is_public config of visor and flushes the config.
func (v *Visor) SetIsPublic(public bool) error {
	v.conf.Public = public
	// Leaving the service discovery can take seconds.
	go v.publicVisorApply()
	return v.conf.Flush()
}

// GetIsPublic returns the current is_public config setting.
func (v *Visor) GetIsPublic() bool {
	return v.conf.Public
}

// GetRuntimeConfig returns the running config JSON with the SK redacted. The PK is kept but
// not editable on save.
func (v *Visor) GetRuntimeConfig() ([]byte, error) {
	b, err := json.MarshalIndent(v.conf, "", "  ")
	if err != nil {
		return nil, err
	}
	return redactSecrets(b), nil
}

// GetConfigPath returns the config's path, "stdin" for stdin or --config-arg, or "".
func (v *Visor) GetConfigPath() (string, error) {
	return visorconfig.VisorConfigFile, nil
}

// PublicAutoconnectStatus returns whether public autoconnect is currently running
func (v *Visor) PublicAutoconnectStatus() (bool, error) {
	return v.PublicAutoconnectRunning(), nil
}
