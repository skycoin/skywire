// Package visorapi pkg/visor/visorapi/client.go c3-vis-core
package visorapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgasync"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skymail"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
)

// closeOnConsecTimeouts is how many CONSECUTIVE per-call deadline
// expiries (with no completed call in between) it takes before Call
// gives up on the underlying conn and closes it.
//
// Why not close on the first timeout (the old behavior): the
// hypervisor holds ONE persistent RPC conn per remote visor, shared
// by the 30s background summary poll, `hv ls` listings, the
// sub-hypervisor tree probes, and pty/proxy control. Under load — a
// fleet-wide update ripple, or the re-registration stampede after
// the hypervisor itself restarts — a Summary reply (which carries
// every transport summary, easily 100+ entries) can take longer than
// the 20s call deadline while the conn is perfectly alive. Closing
// the conn on that single slow call permanently shuts down the
// net/rpc client ("connection is shut down" on every later call) and
// the row stays dead until the remote notices the close — up to its
// 90s idle timeout when close propagation is unreliable (skynet
// conns) — and redials. Each listing/poll round then re-kills the
// freshly re-registered conn, so operators saw half the fleet
// flapping "connection is shut down (cached Ns ago)" for as long as
// the congestion lasted.
//
// Three consecutive timeouts (~60s of nothing completing at the
// default 20s deadline) still recovers a genuinely blackholed conn
// on roughly the same timescale as the remote's own 90s idle-redial,
// without nuking merely-slow conns. Any completed call — success OR
// a server-side error reply, both prove the conn round-trips —
// resets the count.
const closeOnConsecTimeouts = 3

// API provides methods to call an RPC Server.
// It implements API
type rpcClient struct {
	log     logging.FieldLogger
	timeout time.Duration
	conn    io.ReadWriteCloser
	client  *rpc.Client
	prefix  string
	FixGob  bool

	// consecTimeouts counts per-call deadline expiries since the last
	// completed call. See closeOnConsecTimeouts.
	consecTimeouts atomic.Int32

	// proxyTarget, when non-nil, rewrites every Call so the request
	// goes to the LOCAL visor's TransportRPCCall method (over the
	// existing rc.client connection), which then proxies the call to
	// the named remote visor over a skywire transport. All 167
	// typed visor.API methods funnel through rc.Call, so setting
	// proxyTarget once routes ALL of them to the remote visor —
	// no per-method wrapper code. Used by CLI's --rpc skynet://<pk>.
	proxyTarget *cipher.PubKey

	// rec, when set, records calls instead of sending them. See record.go.
	rec *CallRecorder
}

// NewRPCClient creates a new API.
func NewRPCClient(log logging.FieldLogger, conn io.ReadWriteCloser, prefix string, timeout time.Duration) API {
	if log == nil {
		log = logging.MustGetLogger("visor_rpc_client")
	}
	return &rpcClient{
		log:     log,
		timeout: timeout,
		conn:    conn,
		client:  rpc.NewClient(conn),
		prefix:  prefix,
	}
}

// NewProxyRPCClient wraps a local rpc.Client connection so that
// every Call against the returned API is transparently routed to a
// remote visor via the local visor's TransportRPCCall method.
//
// Use case: `skywire cli visor info --rpc skynet://<pk>` — the CLI
// dials the LOCAL visor as usual, but every typed method (Summary,
// Health, Overview, ...) gets dispatched on the remote visor
// identified by remotePK. Auth: the local visor's PK must be in
// the remote's hypervisor or dmsgpty whitelist (TransportRPCServer
// enforces this on the receiving side).
//
// Limitation: methods with structured Go args (AddTransport,
// SetMinHops, etc.) don't currently survive the TransportRPCCall
// JSON-bytes wire format. No-arg query methods (the bulk of what
// the CLI does) work directly.
func NewProxyRPCClient(log logging.FieldLogger, conn io.ReadWriteCloser, prefix string, timeout time.Duration, remotePK cipher.PubKey) API {
	if log == nil {
		log = logging.MustGetLogger("visor_rpc_client_proxy")
	}
	return &rpcClient{
		log:         log,
		timeout:     timeout,
		conn:        conn,
		client:      rpc.NewClient(conn),
		prefix:      prefix,
		proxyTarget: &remotePK,
	}
}

// Close closes the RPC client connection.
func (rc *rpcClient) Close() error {
	if rc.client != nil {
		rc.log.Debug("Closing RPC client connection")
		err := rc.client.Close()
		if err != nil {
			rc.log.WithError(err).Debug("Error closing RPC client")
		}
		return err
	}
	return nil
}

// Call calls the internal rpc.Client with the serviceMethod arg prefixed.
//
// When proxyTarget is set (constructor was NewProxyRPCClient), the
// call is rewritten to TransportRPCCall on the underlying
// connection — the local visor will open a VStream to the remote
// peer and dispatch the call there, returning the JSON-encoded
// result. This is what makes `--rpc skynet://<pk>` route every
// typed visor.API method through the local visor without writing
// 167 per-method wrappers: each typed method delegates to Call,
// and Call routes based on proxyTarget.
func (rc *rpcClient) Call(method string, args, reply any) error {
	if rc.rec != nil {
		return rc.rec.record(rc.prefix, method, args)
	}
	if rc.proxyTarget != nil {
		return rc.callViaProxy(method, args, reply)
	}

	ctx := context.Background()
	timeout := rc.timeout

	switch method {
	case "AddTransport":
		timeout = skyenv.TransportRPCTimeout
	case "Update":
		timeout = skyenv.UpdateRPCTimeout
	case "ServiceHealth":
		timeout = 2 * time.Minute
	case "MailSend":
		timeout = skymail.SendTimeout
	}

	if timeout != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Now().Add(timeout))
		defer cancel()
	}

	select {
	case call := <-rc.client.Go(rc.prefix+"."+method, args, reply, nil).Done:
		rc.noteCallCompleted(call.Error)
		return call.Error
	case <-ctx.Done():
		rc.noteCallTimeout()
		return ctx.Err()
	}
}

// noteCallCompleted resets the consecutive-timeout count when a call
// actually round-tripped the conn: err == nil, or a server-side error
// reply (rpc.ServerError) — the server answering proves the conn is
// alive. Transport-level failures (rpc.ErrShutdown, io errors) prove
// nothing and leave the count alone.
func (rc *rpcClient) noteCallCompleted(err error) {
	if err == nil {
		rc.consecTimeouts.Store(0)
		return
	}
	if _, ok := errors.AsType[rpc.ServerError](err); ok {
		rc.consecTimeouts.Store(0)
	}
}

// noteCallTimeout records a per-call deadline expiry, closing the
// underlying conn once closeOnConsecTimeouts have accumulated with no
// completed call in between. Closing shuts down the net/rpc client
// (pending and future calls fail fast) and, where close propagation
// works, prompts the peer's serve loop to redial.
func (rc *rpcClient) noteCallTimeout() {
	n := rc.consecTimeouts.Add(1)
	if int(n) < closeOnConsecTimeouts {
		rc.log.WithField("consecutive_timeouts", n).
			Debug("RPC call timed out; keeping conn (not yet at close threshold).")
		return
	}
	rc.log.WithField("consecutive_timeouts", n).
		Warn("Closing rpc conn after consecutive call timeouts.")
	if err := rc.conn.Close(); err != nil {
		rc.log.WithError(err).Warn("Failed to close rpc client after timeout error.")
	}
}

// callViaProxy rewrites a typed RPC call into a TransportRPCCall
// against the local visor. JSON is used as the wire format for
// args/reply because TransportRPCCall takes json.RawMessage bytes
// and the remote visor's TransportRPCServer dispatches the call
// through net/rpc on its side. No-arg methods (most query methods —
// Summary, Health, Overview, etc.) work unconditionally. Methods
// with structured args may not encode cleanly through the JSON
// roundtrip — see the NewProxyRPCClient doc comment.
func (rc *rpcClient) callViaProxy(method string, args, reply any) error {
	argsBytes, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("proxy rpc: marshal args for %s: %w", method, err)
	}
	// "{}" is the empty-struct case — TransportRPCCall's no-arg path
	// expects empty bytes, not the literal "{}". Normalize so
	// rpc_transport_proxy.go's `if len(args) > 0` branch picks the
	// right code path.
	if string(argsBytes) == "{}" {
		argsBytes = nil
	}

	ctx := context.Background()
	timeout := rc.timeout
	if timeout != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Now().Add(timeout))
		defer cancel()
	}

	req := &TransportRPCCallRequest{
		RemotePK: *rc.proxyTarget,
		Method:   rc.prefix + "." + method,
		Args:     argsBytes,
	}
	var resultBytes json.RawMessage
	select {
	case call := <-rc.client.Go(rc.prefix+".TransportRPCCall", req, &resultBytes, nil).Done:
		rc.noteCallCompleted(call.Error)
		if call.Error != nil {
			return call.Error
		}
	case <-ctx.Done():
		rc.noteCallTimeout()
		return ctx.Err()
	}

	// Empty result is valid (no-reply methods like Disable). Skip
	// unmarshal in that case.
	if len(resultBytes) == 0 || string(resultBytes) == "null" {
		return nil
	}
	if err := json.Unmarshal(resultBytes, reply); err != nil {
		return fmt.Errorf("proxy rpc: unmarshal reply for %s: %w", method, err)
	}
	return nil
}

// Summary calls Summary.
func (rc *rpcClient) Summary() (*Summary, error) {
	out := new(Summary)
	err := rc.Call("Summary", &struct{}{}, out)
	return out, err
}

// StateSnapshot calls StateSnapshot.
func (rc *rpcClient) StateSnapshot() (*StateSnapshot, error) {
	out := new(StateSnapshot)
	err := rc.Call("StateSnapshot", &struct{}{}, out)
	return out, err
}

// StateSnapshotProjected calls StateSnapshotProjected with the requested subtree
// keys, so the server builds only those sections.
func (rc *rpcClient) StateSnapshotProjected(fields []string) (*StateSnapshot, error) {
	out := new(StateSnapshot)
	err := rc.Call("StateSnapshotProjected", &StateSnapshotReq{Fields: fields}, out)
	return out, err
}

// Overview calls Overview.
func (rc *rpcClient) Overview() (*Overview, error) {
	out := new(Overview)
	err := rc.Call("Overview", &struct{}{}, out)
	return out, err
}

// Health calls Health
func (rc *rpcClient) Health() (*HealthInfo, error) {
	hi := &HealthInfo{}
	err := rc.Call("Health", &struct{}{}, hi)
	return hi, err
}

// StartupComplete calls StartupComplete
func (rc *rpcClient) StartupComplete() bool {
	var out bool
	if err := rc.Call("StartupComplete", &struct{}{}, &out); err != nil {
		return false
	}
	return out
}

// EnableHypervisor calls EnableHypervisor (runtime only, no persist).
func (rc *rpcClient) EnableHypervisor() error {
	persist := false
	return rc.Call("EnableHypervisor", &persist, &struct{}{})
}

// DisableHypervisor calls DisableHypervisor (runtime only, no persist).
func (rc *rpcClient) DisableHypervisor() error {
	persist := false
	return rc.Call("DisableHypervisor", &persist, &struct{}{})
}

// EnableHypervisorPersist calls EnableHypervisor with persist flag.
func (rc *rpcClient) EnableHypervisorPersist(persist bool) error {
	return rc.Call("EnableHypervisor", &persist, &struct{}{})
}

// DisableHypervisorPersist calls DisableHypervisor with persist flag.
func (rc *rpcClient) DisableHypervisorPersist(persist bool) error {
	return rc.Call("DisableHypervisor", &persist, &struct{}{})
}

// HypervisorEnabled calls HypervisorEnabled
func (rc *rpcClient) HypervisorEnabled() bool {
	var out bool
	if err := rc.Call("HypervisorEnabled", &struct{}{}, &out); err != nil {
		return false
	}
	return out
}

// EnableHypervisorUIPersist starts only the web UI (RPC/tracking unaffected).
func (rc *rpcClient) EnableHypervisorUIPersist(persist bool) error {
	return rc.Call("EnableHypervisorUI", &persist, &struct{}{})
}

// DisableHypervisorUIPersist stops only the web UI (RPC/tracking + hv ls stay up).
func (rc *rpcClient) DisableHypervisorUIPersist(persist bool) error {
	return rc.Call("DisableHypervisorUI", &persist, &struct{}{})
}

// SetHypervisorAuthPersist turns the hypervisor UI login requirement on or off
// at runtime; only the UI HTTP listener is cycled.
func (rc *rpcClient) SetHypervisorAuthPersist(enable, persist bool) error {
	return rc.Call("SetHypervisorAuth", &SetHypervisorAuthIn{Enable: enable, Persist: persist}, &struct{}{})
}

// HypervisorAuthEnabled reports whether the hypervisor UI requires a login.
func (rc *rpcClient) HypervisorAuthEnabled() bool {
	var out bool
	if err := rc.Call("HypervisorAuthEnabled", &struct{}{}, &out); err != nil {
		return false
	}
	return out
}

// HypervisorUIServing calls HypervisorUIServing
func (rc *rpcClient) HypervisorUIServing() bool {
	var out bool
	if err := rc.Call("HypervisorUIServing", &struct{}{}, &out); err != nil {
		return false
	}
	return out
}

// DmsgPortHits calls DmsgPortHits
func (rc *rpcClient) DmsgPortHits() []dmsg.PortHit {
	var out []dmsg.PortHit
	if err := rc.Call("DmsgPortHits", &struct{}{}, &out); err != nil {
		return nil
	}
	return out
}

// Uptime calls Uptime
func (rc *rpcClient) Uptime() (float64, error) {
	var out float64
	err := rc.Call("Uptime", &struct{}{}, &out)
	return out, err
}

// UptimeHistory calls UptimeHistory.
func (rc *rpcClient) UptimeHistory(args UptimeHistoryArgs) (*UptimeHistoryResponse, error) {
	var resp UptimeHistoryResponse
	if err := rc.Call("UptimeHistory", &args, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// SetRewardAddress implements API.
func (rc *rpcClient) SetRewardAddress(r string) (rConfig string, err error) {
	err = rc.Call("SetRewardAddress", &r, &rConfig)
	if err != nil {
		return "", err
	}
	return rConfig, err
}

// SetLANDmsgServer implements API.
func (rc *rpcClient) SetLANDmsgServer(info LANDmsgServerInfo) error {
	var ok bool
	return rc.Call("SetLANDmsgServer", &info, &ok)
}

// GetRewardAddress implements API.
func (rc *rpcClient) GetRewardAddress() (rConfig string, err error) {
	err = rc.Call("GetRewardAddress", &struct{}{}, &rConfig)
	return rConfig, err
}

// DeleteRewardAddress implements API.
func (rc *rpcClient) DeleteRewardAddress() (err error) {
	return rc.Call("DeleteRewardAddress", &struct{}{}, &struct{}{})
}

// Apps calls Apps.
func (rc *rpcClient) Apps() ([]*appserver.AppState, error) {
	states := make([]*appserver.AppState, 0)
	err := rc.Call("Apps", &struct{}{}, &states)
	return states, err
}

// AppCatalog calls AppCatalog.
func (rc *rpcClient) AppCatalog() ([]CatalogEntry, error) {
	out := make([]CatalogEntry, 0)
	err := rc.Call("AppCatalog", &struct{}{}, &out)
	return out, err
}

// App calls App.
func (rc *rpcClient) App(appName string) (*appserver.AppState, error) {
	var state *appserver.AppState
	err := rc.Call("App", appName, &state)
	return state, err
}

// StartApp calls StartApp.
func (rc *rpcClient) StartApp(appName string) error {
	return rc.StartAppWithMode(appName, "")
}

// StartAppWithMode calls StartApp with launcher mode override.
func (rc *rpcClient) StartAppWithMode(appName, launcherMode string) error {
	return rc.Call("StartApp", &StartAppIn{
		AppName:      appName,
		LauncherMode: launcherMode,
	}, &struct{}{})
}

// SetAppRoutingPolicy calls SetAppRoutingPolicy.
func (rc *rpcClient) SetAppRoutingPolicy(appName, path string) error {
	return rc.Call("SetAppRoutingPolicy", &SetAppRoutingPolicyIn{
		AppName: appName,
		Path:    path,
	}, &struct{}{})
}

// AddApp calls AddApp.
func (rc *rpcClient) AddApp(appName, binaryName string) error {
	return rc.Call("AddApp", &SetAppAddIn{
		AppName:    appName,
		BinaryName: binaryName,
	}, &struct{}{})
}

// RegisterApp calls RegisterApp.
func (rc *rpcClient) RegisterApp(procConf appcommon.ProcConfig) (appcommon.ProcKey, error) {
	var procKey appcommon.ProcKey
	err := rc.Call("RegisterApp", procConf, &procKey)
	return procKey, err
}

// DeregisterApp calls DeregisterApp.
func (rc *rpcClient) DeregisterApp(procKey appcommon.ProcKey) error {
	return rc.Call("DeregisterApp", procKey, &struct{}{})
}

// StopApp calls StopApp.
func (rc *rpcClient) StopApp(appName string) error {
	return rc.Call("StopApp", &appName, &struct{}{})
}

// KillApp calls KillApp.
func (rc *rpcClient) KillApp(appName string) error {
	return rc.Call("KillApp", &appName, &struct{}{})
}

// StartVPNClient calls StartVPNClient.
func (rc *rpcClient) StartVPNClient(pk cipher.PubKey) error {
	return rc.StartVPNClientWithMode(pk, "")
}

// StartVPNClientWithMode calls StartVPNClient with launcher mode override.
func (rc *rpcClient) StartVPNClientWithMode(pk cipher.PubKey, launcherMode string) error {
	return rc.Call("StartVPNClient", &StartVPNClientIn{
		PK:           pk,
		LauncherMode: launcherMode,
	}, &struct{}{})
}

// StopVPNClient calls StopVPNClient.
func (rc *rpcClient) StopVPNClient(appName string) error {
	return rc.Call("StopVPNClient", &appName, &struct{}{})
}

// StartSkysocksClient calls StartSkysocksClient.
func (rc *rpcClient) StartSkysocksClient(pk string) error {
	return rc.Call("StartSkysocksClient", pk, &struct{}{})
}

// StopSkysocksCliens calls StopSkysocksCliens.
func (rc *rpcClient) StopSkysocksClients() error {
	return rc.Call("StopSkysocksClients", &struct{}{}, &struct{}{})
}

// SetAppDetailedStatus sets app's detailed state.
func (rc *rpcClient) SetAppDetailedStatus(appName, status string) error {
	return rc.Call("SetAppDetailedStatus", &SetAppStatusIn{
		AppName: appName,
		Status:  status,
	}, &struct{}{})
}

// SetAppError sets app's error.
func (rc *rpcClient) SetAppError(appName, appErr string) error {
	return rc.Call("SetAppError", &SetAppErrorIn{
		AppName: appName,
		Err:     appErr,
	}, &struct{}{})
}

// RestartApp calls `RestartApp`.
func (rc *rpcClient) RestartApp(appName string) error {
	return rc.Call("RestartApp", &appName, &struct{}{})
}

// SetAutoStart calls SetAutoStart.
func (rc *rpcClient) SetAutoStart(appName string, autostart bool) error {
	return rc.Call("SetAutoStart", &SetAutoStartIn{
		AppName:   appName,
		AutoStart: autostart,
	}, &struct{}{})
}

// SetAppWhitelist calls SetAppWhitelist.
func (rc *rpcClient) SetAppWhitelist(appName, whitelist string) error {
	return rc.Call("SetAppWhitelist", &SetAppWhitelistIn{
		AppName:   appName,
		Whitelist: whitelist,
	}, &struct{}{})
}

// AddPtyWhitelist calls AddPtyWhitelist.
func (rc *rpcClient) AddPtyWhitelist(pks []cipher.PubKey) error {
	return rc.Call("AddPtyWhitelist", &AddPtyWhitelistIn{PKs: pks}, &struct{}{})
}

// PtyWhitelist calls PtyWhitelist.
func (rc *rpcClient) PtyWhitelist() (*PtyWhitelist, error) {
	out := new(PtyWhitelist)
	err := rc.Call("PtyWhitelist", &struct{}{}, out)
	return out, err
}

// PtyWhitelistEdit calls PtyWhitelistEdit.
func (rc *rpcClient) PtyWhitelistEdit(op string, pks []cipher.PubKey) (*PtyWhitelist, error) {
	out := new(PtyWhitelist)
	err := rc.Call("PtyWhitelistEdit", &PtyWhitelistEditIn{Op: op, PKs: pks}, out)
	return out, err
}

// SetAppPK calls SetAppPK.
func (rc *rpcClient) SetAppPK(appName string, pk cipher.PubKey) error {
	return rc.Call("SetAppPK", &SetAppPKIn{
		AppName: appName,
		PK:      pk,
	}, &struct{}{})
}

// SetAppKillswitch implements API.
func (rc *rpcClient) SetAppKillswitch(appName string, killswitch bool) error {
	return rc.Call("SetAppKillswitch", &SetAppBoolIn{
		AppName: appName,
		Val:     killswitch,
	}, &struct{}{})
}

// SetAppKillswitch implements API.
func (rc *rpcClient) SetAppNetworkInterface(appName, netifc string) error {
	return rc.Call("SetAppNetworkInterface", &SetAppNetworkInterfaceIn{
		AppName: appName,
		NetIfc:  netifc,
	}, &struct{}{})
}

// SetAppSecure implements API.
func (rc *rpcClient) SetAppSecure(appName string, secure bool) error {
	return rc.Call("SetAppSecure", &SetAppBoolIn{
		AppName: appName,
		Val:     secure,
	}, &struct{}{})
}

// SetAppAddress implements API.
func (rc *rpcClient) SetAppAddress(appName string, address string) error {
	return rc.Call("SetAppAddress", &SetAppStringIn{
		AppName: appName,
		Val:     address,
	}, &struct{}{})
}

// SetAppDNS implements API.
func (rc *rpcClient) SetAppDNS(appName string, dnsAddr string) error {
	return rc.Call("SetAppDNS", &SetAppStringIn{
		AppName: appName,
		Val:     dnsAddr,
	}, &struct{}{})
}

// DoCustomSetting implements API.
func (rc *rpcClient) DoCustomSetting(appName string, customSetting map[string]any) error {
	return rc.Call("DoCustomSetting", &SetAppMapIn{
		AppName: appName,
		Val:     customSetting,
	}, &struct{}{})
}

// DeleteApp implements API.
func (rc *rpcClient) DeleteApp(appName string) error {
	return rc.Call("DeleteApp", &AppNameIn{AppName: appName}, &struct{}{})
}

// SetAppEnv implements API.
func (rc *rpcClient) SetAppEnv(appName, key, value string) error {
	return rc.Call("SetAppEnv", &SetAppEnvIn{
		AppName: appName,
		Key:     key,
		Value:   value,
	}, &struct{}{})
}

// SetAppEnvBatch implements API.
func (rc *rpcClient) SetAppEnvBatch(appName string, env map[string]string) error {
	return rc.Call("SetAppEnvBatch", &SetAppEnvBatchIn{
		AppName: appName,
		Env:     env,
	}, &struct{}{})
}

// SetAppArgs implements API.
func (rc *rpcClient) SetAppArgs(appName string, args []string) error {
	return rc.Call("SetAppArgs", &SetAppArgsIn{AppName: appName, Args: args}, &struct{}{})
}

// GetAppSettings implements API.
func (rc *rpcClient) GetAppSettings(appName string) (AppSettings, error) {
	var out AppSettings
	err := rc.Call("GetAppSettings", &appName, &out)
	return out, err
}

// SetAppSettings implements API.
func (rc *rpcClient) SetAppSettings(appName string, vals map[string]int64, text map[string]string) (AppSettings, error) {
	var out AppSettings
	err := rc.Call("SetAppSettings", &SetAppSettingsIn{AppName: appName, Values: vals, Text: text}, &out)
	return out, err
}

// CutAppTunnel implements API.
func (rc *rpcClient) CutAppTunnel(appName string, rgPort uint16) (uint64, error) {
	var seq uint64
	err := rc.Call("CutAppTunnel", &CutAppTunnelIn{AppName: appName, RGPort: rgPort}, &seq)
	return seq, err
}

// SetAppEnvFull implements API.
func (rc *rpcClient) SetAppEnvFull(appName string, env []string) error {
	return rc.Call("SetAppEnvFull", &SetAppEnvFullIn{AppName: appName, Env: env}, &struct{}{})
}

// SetAppLauncherMode implements API.
func (rc *rpcClient) SetAppLauncherMode(appName, mode string) error {
	return rc.Call("SetAppLauncherMode", &SetAppLauncherModeIn{AppName: appName, Mode: mode}, &struct{}{})
}

// AppHelp implements API.
func (rc *rpcClient) AppHelp(appName string) (string, error) {
	var out string
	if err := rc.Call("AppHelp", &AppNameIn{AppName: appName}, &out); err != nil {
		return "", err
	}
	return out, nil
}

// AppFlags implements API.
func (rc *rpcClient) AppFlags(appName string) (AppFlags, error) {
	var out AppFlags
	err := rc.Call("AppFlags", &AppNameIn{AppName: appName}, &out)
	return out, err
}

// LogsSince calls LogsSince
func (rc *rpcClient) LogsSince(timestamp time.Time, appName string) ([]string, error) {
	res := make([]string, 0)

	err := rc.Call("LogsSince", &AppLogsRequest{
		TimeStamp: timestamp,
		AppName:   appName,
	}, &res)
	if err != nil {
		return nil, err
	}

	return res, nil
}

// RecentAppLog calls RecentAppLog.
func (rc *rpcClient) RecentAppLog(appName, level string) ([]string, error) {
	res := make([]string, 0)

	err := rc.Call("RecentAppLog", &RecentAppLogRequest{
		AppName: appName,
		Level:   level,
	}, &res)
	if err != nil {
		return nil, err
	}

	return res, nil
}

func (rc *rpcClient) GetAppStats(appName string) (appserver.AppStats, error) {
	var stats appserver.AppStats

	if err := rc.Call("GetAppStats", &appName, &stats); err != nil {
		return appserver.AppStats{}, err
	}

	return stats, nil
}

func (rc *rpcClient) GetAppError(appName string) (string, error) {
	var appErr string

	if err := rc.Call("GetAppError", &appName, &appErr); err != nil {
		return appErr, err
	}

	return appErr, nil
}

// GetAppConnectionsSummary get connections stats for the app.
func (rc *rpcClient) GetAppConnectionsSummary(appName string) ([]appserver.ConnectionSummary, error) {
	var summary []appserver.ConnectionSummary

	if err := rc.Call("GetAppConnectionsSummary", &appName, &summary); err != nil {
		return nil, err
	}

	return summary, nil
}

// TransportTypes calls TransportTypes.
func (rc *rpcClient) TransportTypes() ([]string, error) {
	var types []string
	err := rc.Call("TransportTypes", &struct{}{}, &types)
	return types, err
}

// Transports calls Transports.
func (rc *rpcClient) Transports(types []string, pks []cipher.PubKey, logs bool) ([]*TransportSummary, error) {
	transports := make([]*TransportSummary, 0)
	err := rc.Call("Transports", &TransportsIn{
		FilterTypes:   types,
		FilterPubKeys: pks,
		ShowLogs:      logs,
	}, &transports)
	return transports, err
}

// Transport calls Transport.
func (rc *rpcClient) Transport(tid uuid.UUID) (*TransportSummary, error) {
	var summary TransportSummary
	err := rc.Call("Transport", &tid, &summary)
	return &summary, err
}

// AddTransport calls AddTransport.
func (rc *rpcClient) AddTransport(remote cipher.PubKey, tpType string, timeout time.Duration, label string, noRegister bool, skipLatencyProbe bool) (*TransportSummary, error) {
	var summary TransportSummary
	err := rc.Call("AddTransport", &AddTransportIn{
		RemotePK:         remote,
		TpType:           tpType,
		Timeout:          timeout,
		Label:            label,
		NoRegister:       noRegister,
		SkipLatencyProbe: skipLatencyProbe,
	}, &summary)

	return &summary, err
}

// SetSTCPAddr injects an STCP PK table entry at runtime.
func (rc *rpcClient) SetSTCPAddr(pk cipher.PubKey, addr string) error {
	return rc.Call("SetSTCPAddr", &SetSTCPAddrIn{PK: pk, Addr: addr}, &struct{}{})
}

// RemoveTransport calls RemoveTransport.
func (rc *rpcClient) RemoveTransport(tid uuid.UUID) error {
	return rc.Call("RemoveTransport", &tid, &struct{}{})
}

// RemoveAllTransports calls RemoveAllTransports.
func (rc *rpcClient) RemoveAllTransports() error {
	return rc.Call("RemoveAllTransports", &struct{}{}, &struct{}{})
}

func (rc *rpcClient) DiscoverTransportsByPK(pk cipher.PubKey) ([]*transport.Entry, error) {
	entries := make([]*transport.Entry, 0)
	err := rc.Call("DiscoverTransportsByPK", &pk, &entries)
	return entries, err
}

func (rc *rpcClient) DiscoverTransportByID(id uuid.UUID) (*transport.Entry, error) {
	var entry transport.Entry
	err := rc.Call("DiscoverTransportByID", &id, &entry)
	return &entry, err
}

// SetPublicAutoconnect implements API.
func (rc *rpcClient) SetPublicAutoconnect(pAc bool) error {
	return rc.Call("SetPublicAutoconnect", &pAc, &struct{}{})
}

// SetIsPublic implements API.
func (rc *rpcClient) SetIsPublic(public bool) error {
	return rc.Call("SetIsPublic", &public, &struct{}{})
}

// GetIsPublic implements API.
func (rc *rpcClient) GetIsPublic() bool {
	var out bool
	if err := rc.Call("GetIsPublic", &struct{}{}, &out); err != nil {
		return false
	}
	return out
}

// SetRuntimeConfig implements API.
func (rc *rpcClient) SetRuntimeConfig(rawJSON []byte) error {
	return rc.Call("SetRuntimeConfig", &rawJSON, &struct{}{})
}

// SetConfigFields implements API.
func (rc *rpcClient) SetConfigFields(fields map[string]json.RawMessage) ([]ConfigFieldChange, error) {
	var out []ConfigFieldChange
	err := rc.Call("SetConfigFields", &fields, &out)
	return out, err
}

// Skyenv implements API.
func (rc *rpcClient) Skyenv() (SkyenvState, error) {
	var out SkyenvState
	err := rc.Call("Skyenv", &struct{}{}, &out)
	return out, err
}

// SetSkyenv implements API.
func (rc *rpcClient) SetSkyenv(edits SkyenvEdits) (SkyenvState, error) {
	var out SkyenvState
	err := rc.Call("SetSkyenv", &edits, &out)
	return out, err
}

// LocalTransportStats implements API.
func (rc *rpcClient) LocalTransportStats() (*LocalTransportStatsResponse, error) {
	var resp LocalTransportStatsResponse
	if err := rc.Call("LocalTransportStats", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// VisorCharts implements API.
func (rc *rpcClient) VisorCharts(args VisorChartsArgs) (*VisorCharts, error) {
	var out VisorCharts
	if err := rc.Call("VisorCharts", &args, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LocalUptimeStats implements API.
func (rc *rpcClient) LocalUptimeStats(args LocalUptimeArgs) (*LocalUptimeResponse, error) {
	var resp LocalUptimeResponse
	if err := rc.Call("LocalUptimeStats", &args, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// FetchCXO implements API.
func (rc *rpcClient) FetchCXO(args FetchCXOArgs) (*FetchCXOResult, error) {
	var resp FetchCXOResult
	if err := rc.Call("FetchCXO", &args, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CXOStatus implements API.
func (rc *rpcClient) CXOStatus() ([]FeedStatus, error) {
	var resp []FeedStatus
	if err := rc.Call("CXOStatus", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// CXORefreshFeed implements API.
func (rc *rpcClient) CXORefreshFeed(args CXORefreshArgs) (*FeedStatus, error) {
	var resp FeedStatus
	if err := rc.Call("CXORefreshFeed", &args, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GetRuntimeConfig implements API.
func (rc *rpcClient) GetRuntimeConfig() ([]byte, error) {
	var out []byte
	err := rc.Call("GetRuntimeConfig", &struct{}{}, &out)
	return out, err
}

// GetConfigPath implements API.
func (rc *rpcClient) GetConfigPath() (string, error) {
	var out string
	err := rc.Call("GetConfigPath", &struct{}{}, &out)
	return out, err
}

// StartPublicAutoconnect implements API.
func (rc *rpcClient) StartPublicAutoconnect() error {
	return rc.Call("StartPublicAutoconnect", &struct{}{}, &struct{}{})
}

// StopPublicAutoconnect implements API.
func (rc *rpcClient) StopPublicAutoconnect() error {
	return rc.Call("StopPublicAutoconnect", &struct{}{}, &struct{}{})
}

// PublicAutoconnectStatus implements API.
func (rc *rpcClient) PublicAutoconnectStatus() (bool, error) {
	var status bool
	err := rc.Call("PublicAutoconnectStatus", &struct{}{}, &status)
	return status, err
}

// SetExistingTPOnly sets whether to only use existing transports for routing.
func (rc *rpcClient) SetExistingTPOnly(enabled bool) error {
	return rc.Call("SetExistingTPOnly", &enabled, &struct{}{})
}

// SetForceLocalRoutes sets whether to skip the route finder and use local route calculation.
func (rc *rpcClient) SetForceLocalRoutes(enabled bool) error {
	return rc.Call("SetForceLocalRoutes", &enabled, &struct{}{})
}

// SetMuxMode sets the weight distribution mode for mux transport selection.
func (rc *rpcClient) SetMuxMode(mode string) error {
	return rc.Call("SetMuxMode", &mode, &struct{}{})
}

// SetMuxCap sets the adaptive mux active-width ceiling at runtime.
func (rc *rpcClient) SetMuxCap(n int) error {
	return rc.Call("SetMuxCap", &n, &struct{}{})
}

// SetMuxWidth sets the adaptive mux steady active download width at runtime.
func (rc *rpcClient) SetMuxWidth(n int) error {
	return rc.Call("SetMuxWidth", &n, &struct{}{})
}

// SetMuxStandby sets the adaptive mux warm-standby reserve pool size at runtime.
func (rc *rpcClient) SetMuxStandby(n int) error {
	return rc.Call("SetMuxStandby", &n, &struct{}{})
}

// GetRouterSettings returns the unified runtime router knobs.
func (rc *rpcClient) GetRouterSettings() (RouterSettings, error) {
	var out RouterSettings
	if err := rc.Call("GetRouterSettings", &struct{}{}, &out); err != nil {
		return RouterSettings{}, err
	}
	return out, nil
}

// SetRouterSettings sets the unified runtime router knobs.
func (rc *rpcClient) SetRouterSettings(s RouterSettings) error {
	return rc.Call("SetRouterSettings", &s, &struct{}{})
}

// AddMuxRoute adds a leg to the app's active rg using the
// caller-supplied forward/reverse hop lists (same shape 'cli route
// calc' emits). srcPort = 0 picks the only matching rg, or errors
// with the candidate list when more than one is active for the app.
func (rc *rpcClient) AddMuxRoute(appName string, fwd, rev []routing.Hop, srcPort uint16) error {
	return rc.Call("AddMuxRoute", &MuxRouteInput{AppName: appName, Forward: fwd, Reverse: rev, SrcPort: srcPort}, &struct{}{})
}

// GrowMuxRoute adds disjoint legs to the app's active rg until it has
// `target` total legs (failover redundancy); minHops floors the added
// legs' hop count. srcPort disambiguates as in AddMuxRoute. Returns the
// number of legs added.
func (rc *rpcClient) GrowMuxRoute(appName string, target, minHops int, srcPort uint16) (int, error) {
	var added int
	err := rc.Call("GrowMuxRoute", &MuxRouteInput{AppName: appName, Target: target, MinHops: minHops, SrcPort: srcPort}, &added)
	return added, err
}

// GrowMuxFromPool grows the app's tunnel by `legs` additional mux legs, built
// on the routes of the app's STANDBY tunnels to the same exit; minHops floors
// a fallback-planned leg's hop count. srcPort disambiguates as in AddMuxRoute.
// Returns the number of legs added.
func (rc *rpcClient) GrowMuxFromPool(appName string, legs, minHops int, srcPort uint16) (int, error) {
	var added int
	err := rc.Call("GrowMuxFromPool", &MuxRouteInput{AppName: appName, Legs: legs, MinHops: minHops, SrcPort: srcPort}, &added)
	return added, err
}

// RemoveMuxRoute drops the leg over tpID from the app's active rg.
// srcPort disambiguates as in AddMuxRoute.
func (rc *rpcClient) RemoveMuxRoute(appName string, tpID uuid.UUID, srcPort uint16) error {
	return rc.Call("RemoveMuxRoute", &MuxRouteInput{AppName: appName, TransportID: tpID, SrcPort: srcPort}, &struct{}{})
}

// SetMuxDirection pins ("default"/"flipped") or releases ("auto") the
// unidirectional direction→leg-class mapping on all of the app's active
// directional route groups.
func (rc *rpcClient) SetMuxDirection(appName, mode string) error {
	return rc.Call("SetMuxDirection", &MuxDirectionInput{AppName: appName, Mode: mode}, &struct{}{})
}

// ActiveRoutes returns all active routes with app associations and live stats.
func (rc *rpcClient) ActiveRoutes() ([]AppRouteStatus, error) {
	var routes []AppRouteStatus
	err := rc.Call("ActiveRoutes", &struct{}{}, &routes)
	return routes, err
}

// RoutingRules calls RoutingRules.
func (rc *rpcClient) RoutingRules() ([]routing.Rule, error) {
	entries := make([]routing.Rule, 0)
	err := rc.Call("RoutingRules", &struct{}{}, &entries)
	return entries, err
}

// RoutingRule calls RoutingRule.
func (rc *rpcClient) RoutingRule(key routing.RouteID) (routing.Rule, error) {
	var rule routing.Rule
	err := rc.Call("RoutingRule", &key, &rule)
	return rule, err
}

// SaveRoutingRule calls SaveRoutingRule.
func (rc *rpcClient) SaveRoutingRule(rule routing.Rule) error {
	return rc.Call("SaveRoutingRule", &rule, &struct{}{})
}

// RemoveRoutingRule calls RemoveRoutingRule.
func (rc *rpcClient) RemoveRoutingRule(key routing.RouteID) error {
	return rc.Call("RemoveRoutingRule", &key, &struct{}{})
}

// RouteGroups calls RouteGroups.
func (rc *rpcClient) RouteGroups() ([]RouteGroupInfo, error) {
	var routegroups []RouteGroupInfo
	err := rc.Call("RouteGroups", &struct{}{}, &routegroups)
	return routegroups, err
}

// RoutingStats calls RoutingStats.
func (rc *rpcClient) RoutingStats() (routing.RoutingTableStats, error) {
	var stats routing.RoutingTableStats
	err := rc.Call("RoutingStats", &struct{}{}, &stats)
	return stats, err
}

// RoutingPolicies calls RoutingPolicies.
func (rc *rpcClient) RoutingPolicies() (*RoutingPoliciesSummary, error) {
	var summary RoutingPoliciesSummary
	err := rc.Call("RoutingPolicies", &struct{}{}, &summary)
	return &summary, err
}

// RouteGroupMuxInfo calls RouteGroupMuxInfo.
func (rc *rpcClient) RouteGroupMuxInfo(appName string) ([]MuxRouteGroupInfo, error) {
	var infos []MuxRouteGroupInfo
	err := rc.Call("RouteGroupMuxInfo", &appName, &infos)
	return infos, err
}

// FetchServiceData calls FetchServiceData.
func (rc *rpcClient) FetchServiceData(service, path string) ([]byte, error) {
	var data []byte
	err := rc.Call("FetchServiceData", &FetchServiceDataIn{Service: service, Path: path}, &data)
	return data, err
}

// ServiceHealth calls ServiceHealth.
func (rc *rpcClient) ServiceHealth() ([]ServiceHealthEntry, error) {
	var entries []ServiceHealthEntry
	err := rc.Call("ServiceHealth", &struct{}{}, &entries)
	return entries, err
}

// Reload calls Reload.
func (rc *rpcClient) Reload() error {
	return rc.Call("Reload", &struct{}{}, &struct{}{})
}

// Suspend calls Suspend.
func (rc *rpcClient) Suspend() error {
	return rc.Call("Suspend", &struct{}{}, &struct{}{})
}

// Resume calls Resume.
func (rc *rpcClient) Resume() error {
	return rc.Call("Resume", &struct{}{}, &struct{}{})
}

// Suspended calls Suspended.
func (rc *rpcClient) Suspended() (bool, error) {
	var suspended bool
	err := rc.Call("Suspended", &struct{}{}, &suspended)
	return suspended, err
}

// Shutdown calls Shutdown.
func (rc *rpcClient) Shutdown() error {
	return rc.Call("Shutdown", &struct{}{}, &struct{}{})
}

// Exec calls Exec.
func (rc *rpcClient) Exec(command string) ([]byte, error) {
	output := make([]byte, 0)
	err := rc.Call("Exec", &command, &output)
	return output, err
}

// RuntimeLogs calls RuntimeLogs.
func (rc *rpcClient) RuntimeLogs() (string, error) {
	var logs string
	err := rc.Call("RuntimeLogs", &struct{}{}, &logs)
	return logs, err
}

// RuntimeLogsSince calls RuntimeLogsSince. Pass the previous
// response's Latest as `since` to receive only newly-arrived
// entries; pass 0 to fetch the full buffer.
func (rc *rpcClient) RuntimeLogsSince(since int64) (RuntimeLogsDelta, error) {
	var delta RuntimeLogsDelta
	err := rc.Call("RuntimeLogsSince", &since, &delta)
	return delta, err
}

// HostStats calls HostStats.
func (rc *rpcClient) HostStats() (*HostStatsInfo, error) {
	var stats HostStatsInfo
	if err := rc.Call("HostStats", &struct{}{}, &stats); err != nil {
		return nil, err
	}
	return &stats, nil
}

// NetworkView calls NetworkView.
func (rc *rpcClient) NetworkView() (*NetworkViewResponse, error) {
	var resp NetworkViewResponse
	if err := rc.Call("NetworkView", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// SkychatPasswordIsSet calls SkychatPasswordIsSet.
func (rc *rpcClient) SkychatPasswordIsSet() (bool, error) {
	var out bool
	if err := rc.Call("SkychatPasswordIsSet", &struct{}{}, &out); err != nil {
		return false, err
	}
	return out, nil
}

// SkychatHTTP calls SkychatHTTP.
func (rc *rpcClient) SkychatHTTP(in SkychatHTTPIn) (SkychatHTTPOut, error) {
	var out SkychatHTTPOut
	err := rc.Call("SkychatHTTP", &in, &out)
	return out, err
}

// SetSkychatPassword calls SetSkychatPassword.
func (rc *rpcClient) SetSkychatPassword(oldPassword, newPassword string) error {
	return rc.Call("SetSkychatPassword", &SkychatPasswordChangeIn{
		OldPassword: oldPassword,
		NewPassword: newPassword,
	}, &struct{}{})
}

// ClearSkychatPassword calls ClearSkychatPassword.
func (rc *rpcClient) ClearSkychatPassword(oldPassword string) error {
	return rc.Call("ClearSkychatPassword", &oldPassword, &struct{}{})
}

// SkychatLocalAddr calls SkychatLocalAddr.
func (rc *rpcClient) SkychatLocalAddr() (string, error) {
	var addr string
	if err := rc.Call("SkychatLocalAddr", &struct{}{}, &addr); err != nil {
		return "", err
	}
	return addr, nil
}

// RuntimeStats calls RuntimeStats.
func (rc *rpcClient) RuntimeStats() (*RuntimeStatsInfo, error) {
	var stats RuntimeStatsInfo
	err := rc.Call("RuntimeStats", &struct{}{}, &stats)
	return &stats, err
}

// GoroutineDump calls GoroutineDump.
func (rc *rpcClient) GoroutineDump() (string, error) {
	var out string
	err := rc.Call("GoroutineDump", &struct{}{}, &out)
	return out, err
}

// SetMinHops sets the min_hops from visor routing config
func (rc *rpcClient) SetMinHops(hops uint16) error {
	err := rc.Call("SetMinHops", &hops, &struct{}{})
	return err
}

// GetMinHops returns the visor's configured routing.min_hops value.
func (rc *rpcClient) GetMinHops() (uint16, error) {
	var out uint16
	if err := rc.Call("GetMinHops", &struct{}{}, &out); err != nil {
		return 0, err
	}
	return out, nil
}

// SetCalculateRoutes sets the calculate_routes from visor routing config
func (rc *rpcClient) SetCalculateRoutes(enabled bool) error {
	err := rc.Call("SetCalculateRoutes", &enabled, &struct{}{})
	return err
}

// GetCalculateRoutes gets the calculate_routes from visor routing config
func (rc *rpcClient) GetCalculateRoutes() (bool, error) {
	var enabled bool
	err := rc.Call("GetCalculateRoutes", &struct{}{}, &enabled)
	return enabled, err
}

// SetPersistentTransports sets the persistent_transports from visor routing config
func (rc *rpcClient) SetPersistentTransports(pts []transport.PersistentTransports) error {
	err := rc.Call("SetPersistentTransports", &pts, &struct{}{})
	return err
}

// GetPersistentTransports gets the persistent_transports from visor routing config
func (rc *rpcClient) GetPersistentTransports() ([]transport.PersistentTransports, error) {
	var tps []transport.PersistentTransports
	err := rc.Call("GetPersistentTransports", &struct{}{}, &tps)
	return tps, err
}

// GetTransportLogs gets transport log entries from the last N days
func (rc *rpcClient) GetTransportLogs(days int) ([]TransportLogEntry, error) {
	var entries []TransportLogEntry
	err := rc.Call("GetTransportLogs", &days, &entries)
	return entries, err
}

// VPNServers calls VPNServers.
func (rc *rpcClient) VPNServers(version, country string) ([]servicedisc.Service, error) {
	output := []servicedisc.Service{}
	err := rc.Call("VPNServers", &FilterServersIn{ // nolint
		Version: version,
		Country: country,
	}, &output)
	return output, err
}

// ProxyServers calls ProxyServers.
func (rc *rpcClient) ProxyServers(version, country string) ([]servicedisc.Service, error) {
	output := []servicedisc.Service{}
	err := rc.Call("ProxyServers", &FilterServersIn{ // nolint
		Version: version,
		Country: country,
	}, &output)
	return output, err
}

// DeregisterService calls DeregisterService.
func (rc *rpcClient) DeregisterService(pks []cipher.PubKey, serviceType string) error {
	return rc.Call("DeregisterService", &DeregisterServiceIn{
		PKs:         pks,
		ServiceType: serviceType,
	}, &struct{}{})
}

// RemoteVisors calls RemoteVisors.
func (rc *rpcClient) RemoteVisors() ([]string, error) {
	output := []string{}
	rc.Call("RemoteVisors", &struct{}{}, &output) // nolint
	return output, nil
}

// DmsgPtyExec calls DmsgPtyExec.
func (rc *rpcClient) DmsgPtyExec(args DmsgPtyExecArgs) (*pty.CommandExecResult, error) {
	out := new(pty.CommandExecResult)
	if err := rc.Call("DmsgPtyExec", &args, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Ports calls Ports.
func (rc *rpcClient) Ports() (map[string]PortDetail, error) {
	output := map[string]PortDetail{}
	rc.Call("Ports", &struct{}{}, &output) // nolint
	return output, nil
}

// DMSGClientReady return availability of dsmg client
func (rc *rpcClient) DMSGClientReady() (bool, error) {
	var out bool
	err := rc.Call("DMSGClientReady", &struct{}{}, &out)
	return out, err
}

// DMSGServers returns list of connected DMSG servers with latencies
func (rc *rpcClient) DMSGServers() ([]DMSGServerInfo, error) {
	var out []DMSGServerInfo
	err := rc.Call("DMSGServers", &struct{}{}, &out)
	return out, err
}

// ConnectRawTCP calls ConnectRawTCP. network is "skynet" (default;
// empty string treated as skynet) or "dmsg".
func (rc *rpcClient) ConnectRawTCP(network string, remotePK cipher.PubKey, remotePort, localPort int) (uuid.UUID, error) {
	var out uuid.UUID
	err := rc.Call("ConnectRawTCP", &ConnectIn{
		Network:    network,
		RemotePK:   remotePK,
		RemotePort: remotePort,
		LocalPort:  localPort,
	}, &out)
	return out, err
}

// DisconnectRawTCP calls DisconnectRawTCP.
func (rc *rpcClient) DisconnectRawTCP(id uuid.UUID) error {
	err := rc.Call("DisconnectRawTCP", &id, &struct{}{})
	return err
}

// ListRawTCP calls ListRawTCP.
func (rc *rpcClient) ListRawTCP() (map[uuid.UUID]*appnet.RawTCPForwardConn, error) {
	var out map[uuid.UUID]*appnet.RawTCPForwardConn
	err := rc.Call("ListRawTCP", &struct{}{}, &out)
	return out, err
}

// RegisterTCPPort calls RegisterTCPPort.
func (rc *rpcClient) RegisterTCPPort(localPort int) error {
	return rc.Call("RegisterTCPPort", &localPort, &struct{}{})
}

// DialUDPForward calls DialUDPForward (#2607 client-side UDP forward).
func (rc *rpcClient) DialUDPForward(remotePK cipher.PubKey, remotePort, localPort int) error {
	return rc.Call("DialUDPForward", &UDPForwardIn{RemotePK: remotePK, RemotePort: remotePort, LocalPort: localPort}, &struct{}{})
}

// StopUDPForward calls StopUDPForward.
func (rc *rpcClient) StopUDPForward(localPort int) error {
	return rc.Call("StopUDPForward", &localPort, &struct{}{})
}

// ListUDPForwards calls ListUDPForwards.
func (rc *rpcClient) ListUDPForwards() ([]int, error) {
	var out []int
	err := rc.Call("ListUDPForwards", &struct{}{}, &out)
	return out, err
}

// DeregisterTCPPort calls DeregisterTCPPort.
func (rc *rpcClient) DeregisterTCPPort(localPort int) error {
	err := rc.Call("DeregisterTCPPort", &localPort, &struct{}{})
	return err
}

// ListTCPPorts calls ListTCPPorts.
func (rc *rpcClient) ListTCPPorts() ([]int, error) {
	var out []int
	err := rc.Call("ListTCPPorts", &struct{}{}, &out)
	return out, err
}

// RegisterForwardedPort calls RegisterForwardedPort.
func (rc *rpcClient) RegisterForwardedPort(p ForwardedPort) error {
	return rc.Call("RegisterForwardedPort", &p, &struct{}{})
}

// UpdateForwardedPort calls UpdateForwardedPort.
func (rc *rpcClient) UpdateForwardedPort(p ForwardedPort) error {
	return rc.Call("UpdateForwardedPort", &p, &struct{}{})
}

// ListForwardedPorts calls ListForwardedPorts.
func (rc *rpcClient) ListForwardedPorts() ([]ForwardedPort, error) {
	var out []ForwardedPort
	err := rc.Call("ListForwardedPorts", &struct{}{}, &out)
	return out, err
}

// DialPing calls DialPing.
func (rc *rpcClient) DialPing(conf PingConfig) error {
	return rc.Call("DialPing", &conf, &struct{}{})
}

// Ping calls Ping.
func (rc *rpcClient) Ping(conf PingConfig) ([]time.Duration, error) {
	var latencies []time.Duration
	err := rc.Call("Ping", &conf, &latencies)
	return latencies, err
}

// PingOnce calls PingOnce.
func (rc *rpcClient) PingOnce(conf PingConfig) (time.Duration, error) {
	var latency time.Duration
	err := rc.Call("PingOnce", &conf, &latency)
	return latency, err
}

// StopPing calls StopPing.
func (rc *rpcClient) StopPing(pk cipher.PubKey) error {
	return rc.Call("StopPing", &pk, &struct{}{})
}

// StopAllPings calls StopAllPings.
func (rc *rpcClient) StopAllPings() (int, []string, error) {
	var out StopAllPingsOut
	err := rc.Call("StopAllPings", &struct{}{}, &out)
	return out.Stopped, out.Errors, err
}

// DialDmsgPing calls DialDmsgPing.
func (rc *rpcClient) DialDmsgPing(pk cipher.PubKey) error {
	return rc.Call("DialDmsgPing", &pk, &struct{}{})
}

// DmsgPing calls DmsgPing.
func (rc *rpcClient) DmsgPing(conf PingConfig) ([]time.Duration, error) {
	var latencies []time.Duration
	err := rc.Call("DmsgPing", &conf, &latencies)
	return latencies, err
}

// DmsgPingOnce calls DmsgPingOnce.
func (rc *rpcClient) DmsgPingOnce(conf PingConfig) (time.Duration, error) {
	var latency time.Duration
	err := rc.Call("DmsgPingOnce", &conf, &latency)
	return latency, err
}

// StopDmsgPing calls StopDmsgPing.
func (rc *rpcClient) StopDmsgPing(pk cipher.PubKey) error {
	return rc.Call("StopDmsgPing", &pk, &struct{}{})
}

// DialDmsgPingViaServer calls DialDmsgPingViaServer.
func (rc *rpcClient) DialDmsgPingViaServer(pk cipher.PubKey, serverPK cipher.PubKey) error {
	return rc.Call("DialDmsgPingViaServer", &DialDmsgPingViaServerIn{PK: pk, ServerPK: serverPK}, &struct{}{})
}

// GetDmsgPingServerPK calls GetDmsgPingServerPK.
func (rc *rpcClient) GetDmsgPingServerPK(pk cipher.PubKey) (cipher.PubKey, error) {
	var serverPK cipher.PubKey
	err := rc.Call("GetDmsgPingServerPK", &pk, &serverPK)
	return serverPK, err
}

// GetRemoteDmsgServers calls GetRemoteDmsgServers.
func (rc *rpcClient) GetRemoteDmsgServers(pk cipher.PubKey) ([]cipher.PubKey, error) {
	var servers []cipher.PubKey
	err := rc.Call("GetRemoteDmsgServers", &pk, &servers)
	return servers, err
}

// DialDmsgRPC is not supported over standard RPC - use gRPC StreamRemoteSystemStats instead.
func (rc *rpcClient) DialDmsgRPC(_ cipher.PubKey) (net.Conn, error) {
	return nil, fmt.Errorf("DialDmsgRPC not available over standard RPC, use gRPC StreamRemoteSystemStats")
}

// GetPreferredDmsgServer calls GetPreferredDmsgServer.
func (rc *rpcClient) GetPreferredDmsgServer(remotePK cipher.PubKey) (cipher.PubKey, error) {
	var serverPK cipher.PubKey
	err := rc.Call("GetPreferredDmsgServer", &remotePK, &serverPK)
	return serverPK, err
}

// BandwidthTest calls BandwidthTest.
func (rc *rpcClient) BandwidthTest(conf BandwidthTestConfig) (BandwidthResult, error) {
	var result BandwidthResult
	err := rc.Call("BandwidthTest", &conf, &result)
	return result, err
}

// DmsgBandwidthTest calls DmsgBandwidthTest.
func (rc *rpcClient) DmsgBandwidthTest(conf BandwidthTestConfig) (BandwidthResult, error) {
	var result BandwidthResult
	err := rc.Call("DmsgBandwidthTest", &conf, &result)
	return result, err
}

// TestVisor calls TestVisor.
func (rc *rpcClient) TestVisor(conf PingConfig) ([]TestResult, error) {
	var results []TestResult
	err := rc.Call("TestVisor", &conf, &results)
	return results, err
}

// TestProxy calls TestProxy.
func (rc *rpcClient) TestProxy(conf ProxyTestConfig) ([]ProxyTestResult, error) {
	var results []ProxyTestResult
	err := rc.Call("TestProxy", &conf, &results)
	return results, err
}

// ReinitiateModule calls ReinitiateModule.
func (rc *rpcClient) ReinitiateModule(module string) error {
	return rc.Call("ReinitiateModule", &module, &struct{}{})
}

// StartUIServer calls StartUIServer.
func (rc *rpcClient) StartUIServer(addr string) error {
	return rc.Call("StartUIServer", &addr, &struct{}{})
}

// StopUIServer calls StopUIServer.
func (rc *rpcClient) StopUIServer() error {
	return rc.Call("StopUIServer", &struct{}{}, &struct{}{})
}

// UIServerStatus calls UIServerStatus.
func (rc *rpcClient) UIServerStatus() (*UIServerStatus, error) {
	var status UIServerStatus
	err := rc.Call("UIServerStatus", &struct{}{}, &status)
	return &status, err
}

// EmbeddedProxies fetches the runtime state of the in-process
// resolving proxies (dmsgweb / skynetweb).
func (rc *rpcClient) EmbeddedProxies() (*EmbeddedProxiesStatus, error) {
	var status EmbeddedProxiesStatus
	err := rc.Call("EmbeddedProxies", &struct{}{}, &status)
	return &status, err
}

// SetEmbeddedProxyEnabled toggles a resolver on/off at runtime.
func (rc *rpcClient) SetEmbeddedProxyEnabled(kind string, enable bool) error {
	return rc.Call("SetEmbeddedProxyEnabled",
		&SetEmbeddedProxyEnabledRequest{Kind: kind, Enable: enable},
		&struct{}{})
}

// SetEmbeddedProxyUpstream changes the upstream SOCKS5 address at runtime.
func (rc *rpcClient) SetEmbeddedProxyUpstream(kind, addr string) error {
	return rc.Call("SetEmbeddedProxyUpstream",
		&SetEmbeddedProxyUpstreamRequest{Kind: kind, Addr: addr},
		&struct{}{})
}

// SetEmbeddedProxyBind sets a resolver's SOCKS5 bind host at runtime (persisted).
func (rc *rpcClient) SetEmbeddedProxyBind(kind, addr string) error {
	return rc.Call("SetEmbeddedProxyBind",
		&SetEmbeddedProxyBindRequest{Kind: kind, Addr: addr},
		&struct{}{})
}

// DmsgHTTP performs an HTTP request over dmsg using the visor's dmsg client.
func (rc *rpcClient) DmsgHTTP(req DmsgHTTPRequest) (*DmsgHTTPResponse, error) {
	var resp DmsgHTTPResponse
	err := rc.Call("DmsgHTTP", &req, &resp)
	return &resp, err
}

// SkynetHTTP performs an HTTP request over skynet using the visor's router.
func (rc *rpcClient) SkynetHTTP(req SkynetHTTPRequest) (*SkynetHTTPResponse, error) {
	var resp SkynetHTTPResponse
	err := rc.Call("SkynetHTTP", &req, &resp)
	return &resp, err
}

// VisorSCP asks the visor to perform a dmsgscp transfer to a peer
// over the chosen transport (dmsg or skynet). See api_visor_scp.go
// for the protocol details.
func (rc *rpcClient) VisorSCP(req VisorSCPRequest) error {
	var ok bool
	return rc.Call("VisorSCP", &req, &ok)
}

// VisorSCPCancel stops the VisorSCP transfer that was started with id.
func (rc *rpcClient) VisorSCPCancel(id string) error {
	var ok bool
	return rc.Call("VisorSCPCancel", &id, &ok)
}

// VisorSCPProgress returns how far the VisorSCP transfer started with id is.
func (rc *rpcClient) VisorSCPProgress(id string) (*VisorSCPTransferred, error) {
	var out VisorSCPTransferred
	return &out, rc.Call("VisorSCPProgress", &id, &out)
}

// VisorSCPTree copies several files, folders or what a wildcard names.
func (rc *rpcClient) VisorSCPTree(req VisorSCPTreeRequest) (*VisorSCPTreeResult, error) {
	var out VisorSCPTreeResult
	return &out, rc.Call("VisorSCPTree", &req, &out)
}

// VisorCat asks the visor to open or accept a peer stream over the
// chosen transport and bridge it to a 127.0.0.1 loopback the CLI
// can dial. See api_visor_cat.go for the splice contract.
func (rc *rpcClient) VisorCat(req VisorCatRequest) (*VisorCatResponse, error) {
	var resp VisorCatResponse
	if err := rc.Call("VisorCat", &req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DmsgProbe checks dmsg reachability of a remote PK on a given port.
func (rc *rpcClient) DmsgProbe(pk cipher.PubKey, port uint16) (bool, error) {
	var reachable bool
	err := rc.Call("DmsgProbe", &DmsgProbeRequest{PK: pk, Port: port}, &reachable)
	return reachable, err
}

// DmsgProbeReason checks dmsg reachability and reports the failure reason.
func (rc *rpcClient) DmsgProbeReason(pk cipher.PubKey, port uint16) (bool, string, error) {
	var resp DmsgProbeReasonResponse
	err := rc.Call("DmsgProbeReason", &DmsgProbeRequest{PK: pk, Port: port}, &resp)
	return resp.Reachable, resp.Reason, err
}

// DmsgProbeViaServer checks dmsg reachability of a remote PK:port forced
// through a specific dmsg server.
func (rc *rpcClient) DmsgProbeViaServer(pk cipher.PubKey, port uint16, serverPK cipher.PubKey) (bool, error) {
	var reachable bool
	err := rc.Call("DmsgProbeViaServer", &DmsgProbeViaServerRequest{PK: pk, Port: port, ServerPK: serverPK}, &reachable)
	return reachable, err
}

// SkynetProbe checks reachability of a remote PK:port over skynet.
func (rc *rpcClient) SkynetProbe(pk cipher.PubKey, port uint16) (bool, error) {
	var reachable bool
	err := rc.Call("SkynetProbe", &DmsgProbeRequest{PK: pk, Port: port}, &reachable)
	return reachable, err
}

// DmsgConnectAll triggers a one-shot connect-to-all-dmsg-servers action.
func (rc *rpcClient) DmsgConnectAll() (*DmsgConnectAllResult, error) {
	var resp DmsgConnectAllResult
	if err := rc.Call("DmsgConnectAll", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// SetDmsgSessionsCount persists sessions_count and triggers a connect-all.
func (rc *rpcClient) SetDmsgSessionsCount(count int) (*DmsgConnectAllResult, error) {
	var resp DmsgConnectAllResult
	if err := rc.Call("SetDmsgSessionsCount", &count, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DmsgConverge optionally sets the dmsg carrier preference (empty = leave
// as-is) and runs one carrier-convergence pass on the main dmsg client.
func (rc *rpcClient) DmsgConverge(carriers []string) (*DmsgConvergeResult, error) {
	var resp DmsgConvergeResult
	if err := rc.Call("DmsgConverge", &carriers, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DmsgSessions returns the current dmsg session state of every dmsg client
// running inside the visor (main / route_setup / transport_setup).
func (rc *rpcClient) DmsgSessions() (*DmsgClientSessions, error) {
	var resp DmsgClientSessions
	if err := rc.Call("DmsgSessions", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// RegisterCXOFeed implements API.
func (rc *rpcClient) RegisterCXOFeed(name string, dmsgPort uint16, description string) error {
	return rc.Call("RegisterCXOFeed", &RegisterCXOFeedRequest{
		Name:        name,
		DmsgPort:    dmsgPort,
		Description: description,
	}, &struct{}{})
}

// UnregisterCXOFeed implements API.
func (rc *rpcClient) UnregisterCXOFeed(name string) error {
	return rc.Call("UnregisterCXOFeed", &name, &struct{}{})
}

// ListCXOFeeds implements API.
func (rc *rpcClient) ListCXOFeeds() []logserver.CXOFeedEntry {
	var resp []logserver.CXOFeedEntry
	if err := rc.Call("ListCXOFeeds", &struct{}{}, &resp); err != nil {
		return nil
	}
	return resp
}

// PairAdd implements API.
func (rc *rpcClient) PairAdd(peerPK cipher.PubKey) error {
	return rc.Call("PairAdd", &PairAddRequest{PeerPK: peerPK}, &struct{}{})
}

// PairList implements API.
func (rc *rpcClient) PairList() ([]PairInfo, error) {
	var resp []PairInfo
	err := rc.Call("PairList", &struct{}{}, &resp)
	return resp, err
}

// PairRemove implements API.
func (rc *rpcClient) PairRemove(peerPK cipher.PubKey) error {
	return rc.Call("PairRemove", &peerPK, &struct{}{})
}

// PairMarkActive implements API.
func (rc *rpcClient) PairMarkActive(peerPK cipher.PubKey) error {
	return rc.Call("PairMarkActive", &peerPK, &struct{}{})
}

// PairSend implements API.
func (rc *rpcClient) PairSend(peerPK cipher.PubKey, text string) (string, error) {
	var id string
	err := rc.Call("PairSend", &PairSendRequest{PeerPK: peerPK, Text: text}, &id)
	return id, err
}

// PairDelete implements API.
func (rc *rpcClient) PairDelete(peerPK cipher.PubKey, id string) error {
	return rc.Call("PairDelete", &PairDeleteRequest{PeerPK: peerPK, ID: id}, &struct{}{})
}

// PairPoll implements API.
func (rc *rpcClient) PairPoll(since time.Time) ([]PairMessage, error) {
	var resp []PairMessage
	err := rc.Call("PairPoll", &PairPollRequest{Since: since}, &resp)
	return resp, err
}

// GroupCreate implements API.
func (rc *rpcClient) GroupCreate(args GroupCreateArgs) (GroupInfo, string, error) {
	var resp GroupCreateResponse
	if err := rc.Call("GroupCreate", &args, &resp); err != nil {
		return GroupInfo{}, "", err
	}
	return resp.Info, resp.Invite, nil
}

// GroupJoin implements API.
func (rc *rpcClient) GroupJoin(args GroupJoinArgs) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupJoin", &args, &resp)
	return resp, err
}

// ProfileGet implements API.
func (rc *rpcClient) ProfileGet() (Profile, error) {
	var resp Profile
	err := rc.Call("ProfileGet", &struct{}{}, &resp)
	return resp, err
}

// ProfileSet implements API.
func (rc *rpcClient) ProfileSet(args ProfileSetArgs) (Profile, error) {
	var resp Profile
	err := rc.Call("ProfileSet", &args, &resp)
	return resp, err
}

// ProfileFetch implements API.
func (rc *rpcClient) ProfileFetch(pk cipher.PubKey) (Profile, error) {
	var resp Profile
	err := rc.Call("ProfileFetch", &pk, &resp)
	return resp, err
}

// GroupResolve implements API.
func (rc *rpcClient) GroupResolve(args GroupResolveArgs) (GroupResolveResult, error) {
	var resp GroupResolveResult
	err := rc.Call("GroupResolve", &args, &resp)
	return resp, err
}

// GroupSetListed implements API.
func (rc *rpcClient) GroupSetListed(id string, listed bool) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupSetListed", &GroupSetListedRequest{ID: id, Listed: listed}, &resp)
	return resp, err
}

// GroupSetMeta implements API.
func (rc *rpcClient) GroupSetMeta(args GroupSetMetaArgs) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupSetMeta", &args, &resp)
	return resp, err
}

// GroupRefreshMeta implements API.
func (rc *rpcClient) GroupRefreshMeta(id string) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupRefreshMeta", &id, &resp)
	return resp, err
}

// GroupCatalog implements API.
func (rc *rpcClient) GroupCatalog(host cipher.PubKey) ([]GroupCatalogEntry, bool, error) {
	var resp GroupCatalogResponse
	err := rc.Call("GroupCatalog", &host, &resp)
	return resp.Entries, resp.Truncated, err
}

// GroupAskAgain implements API.
func (rc *rpcClient) GroupAskAgain(id string) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupAskAgain", &id, &resp)
	return resp, err
}

// GroupList implements API.
func (rc *rpcClient) GroupList() ([]GroupInfo, error) {
	var resp []GroupInfo
	err := rc.Call("GroupList", &struct{}{}, &resp)
	return resp, err
}

// GroupGet implements API.
func (rc *rpcClient) GroupGet(id string) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupGet", &id, &resp)
	return resp, err
}

// GroupInvite implements API.
func (rc *rpcClient) GroupInvite(id string) (string, error) {
	var resp string
	err := rc.Call("GroupInvite", &id, &resp)
	return resp, err
}

// GroupAddMember implements API.
func (rc *rpcClient) GroupAddMember(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupAddMember", &GroupAddMemberRequest{ID: id, NewPK: pk}, &resp)
	return resp, err
}

// GroupJoinRequests implements API.
func (rc *rpcClient) GroupJoinRequests(id string) ([]GroupJoinRequest, error) {
	var resp []GroupJoinRequest
	err := rc.Call("GroupJoinRequests", &id, &resp)
	return resp, err
}

// GroupApproveJoin implements API.
func (rc *rpcClient) GroupApproveJoin(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupApproveJoin", &GroupPeerRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupDenyJoin implements API.
func (rc *rpcClient) GroupDenyJoin(id string, pk cipher.PubKey) error {
	return rc.Call("GroupDenyJoin", &GroupPeerRequest{ID: id, PK: pk}, &struct{}{})
}

// GroupRemoveMember implements API.
func (rc *rpcClient) GroupRemoveMember(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupRemoveMember", &GroupPeerRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupRotateKey implements API.
func (rc *rpcClient) GroupRotateKey(id string) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupRotateKey", &id, &resp)
	return resp, err
}

// GroupSetJoinPoW implements API.
func (rc *rpcClient) GroupSetJoinPoW(id string, bits uint8) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupSetJoinPoW", &GroupJoinPoWRequest{ID: id, Bits: bits}, &resp)
	return resp, err
}

// GroupSetPeerBackfill implements API.
func (rc *rpcClient) GroupSetPeerBackfill(id string, enabled bool) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupSetPeerBackfill", &GroupPeerBackfillRequest{ID: id, Enabled: enabled}, &resp)
	return resp, err
}

// GroupBanMember implements API.
func (rc *rpcClient) GroupBanMember(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupBanMember", &GroupPeerRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupUnbanMember implements API.
func (rc *rpcClient) GroupUnbanMember(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupUnbanMember", &GroupPeerRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupMuteMember implements API.
func (rc *rpcClient) GroupMuteMember(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupMuteMember", &GroupPeerRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupUnmuteMember implements API.
func (rc *rpcClient) GroupUnmuteMember(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupUnmuteMember", &GroupPeerRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupSetReadOnly implements API.
func (rc *rpcClient) GroupSetReadOnly(id string, readOnly bool) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupSetReadOnly", &GroupReadOnlyRequest{ID: id, ReadOnly: readOnly}, &resp)
	return resp, err
}

// GroupPromoteAdmin implements API.
func (rc *rpcClient) GroupPromoteAdmin(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupPromoteAdmin", &GroupPromoteAdminRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupDemoteAdmin implements API.
func (rc *rpcClient) GroupDemoteAdmin(id string, pk cipher.PubKey) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupDemoteAdmin", &GroupPromoteAdminRequest{ID: id, PK: pk}, &resp)
	return resp, err
}

// GroupSend implements API.
func (rc *rpcClient) GroupSend(args GroupSendArgs) error {
	return rc.Call("GroupSend", &args, &struct{}{})
}

// GroupFileKey implements API.
func (rc *rpcClient) GroupFileKey(args GroupFileKeyArgs) (GroupFileKeyResult, error) {
	var resp GroupFileKeyResult
	err := rc.Call("GroupFileKey", &args, &resp)
	return resp, err
}

// GroupUnsend implements API.
func (rc *rpcClient) GroupUnsend(args GroupUnsendArgs) error {
	return rc.Call("GroupUnsend", &args, &struct{}{})
}

// GroupRemoveMessage implements API.
func (rc *rpcClient) GroupRemoveMessage(args GroupRemoveMessageArgs) error {
	return rc.Call("GroupRemoveMessage", &args, &struct{}{})
}

// GroupPin implements API.
func (rc *rpcClient) GroupPin(args GroupPinArgs) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupPin", &args, &resp)
	return resp, err
}

// GroupSetPermissions implements API.
func (rc *rpcClient) GroupSetPermissions(args GroupPermissionsArgs) (GroupInfo, error) {
	var resp GroupInfo
	err := rc.Call("GroupSetPermissions", &args, &resp)
	return resp, err
}

// GroupPoll implements API.
func (rc *rpcClient) GroupPoll(since time.Time) ([]GroupMessage, error) {
	var resp []GroupMessage
	err := rc.Call("GroupPoll", &GroupPollRequest{Since: since}, &resp)
	return resp, err
}

// GroupWait implements API.
func (rc *rpcClient) GroupWait(since time.Time, wait time.Duration) ([]GroupMessage, error) {
	var resp []GroupMessage
	err := rc.Call("GroupWait", &GroupWaitRequest{Since: since, Wait: wait}, &resp)
	return resp, err
}

// GroupDelete implements API.
func (rc *rpcClient) GroupDelete(id string) error {
	return rc.Call("GroupDelete", &id, &struct{}{})
}

// GroupForget implements API.
func (rc *rpcClient) GroupForget(id string) error {
	return rc.Call("GroupForget", &id, &struct{}{})
}

// GroupLeave implements API.
func (rc *rpcClient) GroupLeave(id string) error {
	return rc.Call("GroupLeave", &id, &struct{}{})
}

// VoiceCall implements API.
func (rc *rpcClient) VoiceCall(peer cipher.PubKey) (string, error) {
	var id string
	err := rc.Call("VoiceCall", &peer, &id)
	return id, err
}

// VoiceHangup implements API.
func (rc *rpcClient) VoiceHangup(callID string) error {
	return rc.Call("VoiceHangup", &callID, &struct{}{})
}

// VoiceActive implements API.
func (rc *rpcClient) VoiceActive() ([]string, error) {
	var out []string
	err := rc.Call("VoiceActive", &struct{}{}, &out)
	return out, err
}

// VoiceAnswer implements API.
func (rc *rpcClient) VoiceAnswer(callID string) error {
	return rc.Call("VoiceAnswer", &callID, &struct{}{})
}

// VoiceDecline implements API.
func (rc *rpcClient) VoiceDecline(callID string) error {
	return rc.Call("VoiceDecline", &callID, &struct{}{})
}

// VoiceDial implements API.
func (rc *rpcClient) VoiceDial(peer cipher.PubKey) (string, error) {
	var out string
	err := rc.Call("VoiceDial", &peer, &out)
	return out, err
}

// VoiceDialing implements API.
func (rc *rpcClient) VoiceDialing() ([]VoiceDialingInfo, error) {
	var out []VoiceDialingInfo
	err := rc.Call("VoiceDialing", &struct{}{}, &out)
	return out, err
}

// VoiceSetBlocked implements API.
func (rc *rpcClient) VoiceSetBlocked(peers []cipher.PubKey) error {
	return rc.Call("VoiceSetBlocked", &peers, &struct{}{})
}

// VoiceSetApproval implements API.
func (rc *rpcClient) VoiceSetApproval(approval VoiceApproval) error {
	return rc.Call("VoiceSetApproval", &approval, &struct{}{})
}

// VoiceRefused implements API.
func (rc *rpcClient) VoiceRefused() ([]VoiceRefusedInfo, error) {
	var out []VoiceRefusedInfo
	err := rc.Call("VoiceRefused", &struct{}{}, &out)
	return out, err
}

// VoiceSetRingback implements API.
func (rc *rpcClient) VoiceSetRingback(tone VoiceRingback) error {
	return rc.Call("VoiceSetRingback", &tone, &struct{}{})
}

// VoiceRingback implements API.
func (rc *rpcClient) VoiceRingback() (VoiceRingback, error) {
	var out VoiceRingback
	err := rc.Call("VoiceRingback", &struct{}{}, &out)
	return out, err
}

// VoiceDialRingback implements API.
func (rc *rpcClient) VoiceDialRingback(callID string) (VoiceRingback, error) {
	var out VoiceRingback
	err := rc.Call("VoiceDialRingback", &callID, &out)
	return out, err
}

// VoiceIncoming implements API.
func (rc *rpcClient) VoiceIncoming() ([]string, error) {
	var out []string
	err := rc.Call("VoiceIncoming", &struct{}{}, &out)
	return out, err
}

// VoiceCallAudio implements API.
func (rc *rpcClient) VoiceCallAudio(callID string) (sent, recv []int16, err error) {
	var out VoiceAudioSnapshot
	if err = rc.Call("VoiceCallAudio", &callID, &out); err != nil {
		return nil, nil, err
	}
	return out.Sent, out.Recv, nil
}

// VoiceCallDevices implements API.
func (rc *rpcClient) VoiceCallDevices(callID string) (VoiceDevices, error) {
	var out VoiceDevices
	err := rc.Call("VoiceCallDevices", &callID, &out)
	return out, err
}

// VoiceMute implements API.
func (rc *rpcClient) VoiceMute(callID string, mic, speaker bool) error {
	return rc.Call("VoiceMute", &VoiceMuteReq{CallID: callID, Mic: mic, Speaker: speaker}, &struct{}{})
}

// GroupHistory implements API. Returns persisted group messages from
// the visor's history store; returns the wrapped ErrGroupHistoryDisabled
// when persistence is off.
func (rc *rpcClient) GroupHistory(groupID string, limit int) ([]GroupMessage, error) {
	var resp []GroupMessage
	err := rc.Call("GroupHistory", &GroupHistoryRequest{GroupID: groupID, Limit: limit}, &resp)
	return resp, err
}

// GroupHistoryPage implements API.
func (rc *rpcClient) GroupHistoryPage(args GroupHistoryPageArgs) ([]GroupMessage, error) {
	var resp []GroupMessage
	err := rc.Call("GroupHistoryPage", &args, &resp)
	return resp, err
}

// GroupHistoryGroups implements API. Returns the set of group IDs
// that have any persisted messages on disk.
func (rc *rpcClient) GroupHistoryGroups() ([]string, error) {
	var resp []string
	err := rc.Call("GroupHistoryGroups", &struct{}{}, &resp)
	return resp, err
}

// TPSStatus returns the status of the embedded TPS.
func (rc *rpcClient) TPSStatus() (*TPSStatus, error) {
	var status TPSStatus
	err := rc.Call("TPSStatus", &struct{}{}, &status)
	return &status, err
}

// TPSAddTransport adds a transport on a target visor using the embedded TPS.
func (rc *rpcClient) TPSAddTransport(targetPK, remotePK cipher.PubKey, tpType string) (*TPSTransportResponse, error) {
	var resp TPSTransportResponse
	err := rc.Call("TPSAddTransport", &TPSAddTransportIn{
		TargetPK: targetPK,
		RemotePK: remotePK,
		TpType:   tpType,
	}, &resp)
	return &resp, err
}

// TPSRemoveTransport removes a transport on a target visor using the embedded TPS.
func (rc *rpcClient) TPSRemoveTransport(targetPK cipher.PubKey, tpID uuid.UUID) error {
	return rc.Call("TPSRemoveTransport", &TPSRemoveTransportIn{
		TargetPK: targetPK,
		TpID:     tpID,
	}, &struct{}{})
}

// TPSGetTransports gets transports from a target visor using the embedded TPS.
func (rc *rpcClient) TPSGetTransports(targetPK cipher.PubKey) ([]TPSTransportResponse, error) {
	var resp []TPSTransportResponse
	err := rc.Call("TPSGetTransports", &targetPK, &resp)
	return resp, err
}

// GetTransportSetupNodes returns the whitelisted transport setup node public keys.
func (rc *rpcClient) GetTransportSetupNodes() ([]cipher.PubKey, error) {
	var resp []cipher.PubKey
	err := rc.Call("GetTransportSetupNodes", &struct{}{}, &resp)
	return resp, err
}

// GetTransportSetupNodesSorted returns TPS nodes sorted by health (healthy first).
func (rc *rpcClient) GetTransportSetupNodesSorted() ([]cipher.PubKey, error) {
	var resp []cipher.PubKey
	err := rc.Call("GetTransportSetupNodesSorted", &struct{}{}, &resp)
	return resp, err
}

// GetRouteSetupNodesSorted returns RSN nodes sorted by health (healthy first).
func (rc *rpcClient) GetRouteSetupNodesSorted() ([]cipher.PubKey, error) {
	var resp []cipher.PubKey
	err := rc.Call("GetRouteSetupNodesSorted", &struct{}{}, &resp)
	return resp, err
}

// GetTPSHealth returns health status for all configured TPS nodes.
func (rc *rpcClient) GetTPSHealth() ([]NodeHealth, error) {
	var resp []NodeHealth
	err := rc.Call("GetTPSHealth", &struct{}{}, &resp)
	return resp, err
}

// GetRSNHealth returns health status for all configured RSN nodes.
func (rc *rpcClient) GetRSNHealth() ([]NodeHealth, error) {
	var resp []NodeHealth
	err := rc.Call("GetRSNHealth", &struct{}{}, &resp)
	return resp, err
}

// RouteSetupStats returns a snapshot of the embedded Route Setup Node's stats.
func (rc *rpcClient) RouteSetupStats() (*setupmetrics.StatsSnapshot, error) {
	var resp setupmetrics.StatsSnapshot
	if err := rc.Call("RouteSetupStats", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ResetRouteSetupStats clears all counters on the embedded RSN stats collector.
func (rc *rpcClient) ResetRouteSetupStats() error {
	return rc.Call("ResetRouteSetupStats", &struct{}{}, &struct{}{})
}

// TPSExternalHealthCheck dials an external TPS over dmsg and performs a health check.
func (rc *rpcClient) TPSExternalHealthCheck(tpsPK cipher.PubKey) error {
	return rc.Call("TPSExternalHealthCheck", &tpsPK, &struct{}{})
}

// TPSExternalAddTransport requests transport setup via an external TPS.
func (rc *rpcClient) TPSExternalAddTransport(tpsPK, targetPK, remotePK cipher.PubKey, tpType string) (*TPSTransportResponse, error) {
	var resp TPSTransportResponse
	err := rc.Call("TPSExternalAddTransport", &TPSExternalAddTransportIn{
		TPSPK:    tpsPK,
		TargetPK: targetPK,
		RemotePK: remotePK,
		TpType:   tpType,
	}, &resp)
	return &resp, err
}

// TPSExternalGetTransports gets transports from a target visor via an external TPS.
func (rc *rpcClient) TPSExternalGetTransports(tpsPK, targetPK cipher.PubKey) ([]TPSTransportResponse, error) {
	var resp []TPSTransportResponse
	err := rc.Call("TPSExternalGetTransports", &TPSExternalGetTransportsIn{
		TPSPK:    tpsPK,
		TargetPK: targetPK,
	}, &resp)
	return resp, err
}

// DmsgPorterStats returns ephemeral port reservation counts.
func (rc *rpcClient) DmsgPorterStats() (*DmsgPorterStatus, error) {
	var resp DmsgPorterStatus
	if err := rc.Call("DmsgPorterStats", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DmsgPorterReset frees all ephemeral port reservations.
func (rc *rpcClient) DmsgPorterReset() (*DmsgPorterStatus, error) {
	var resp DmsgPorterStatus
	if err := rc.Call("DmsgPorterReset", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// DmsgPorterDiag returns detailed ephemeral port diagnostics for the RSN porter.
func (rc *rpcClient) DmsgPorterDiag() (*netutil.EphemeralDiagResult, error) {
	var resp netutil.EphemeralDiagResult
	if err := rc.Call("DmsgPorterDiag", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// AddHypervisor connects to a remote hypervisor at runtime.
func (rc *rpcClient) AddHypervisor(pk cipher.PubKey) error {
	return rc.Call("AddHypervisor", &pk, &struct{}{})
}

// PendingHypervisors calls PendingHypervisors.
func (rc *rpcClient) PendingHypervisors() ([]PendingHypervisor, error) {
	var out []PendingHypervisor
	err := rc.Call("PendingHypervisors", &struct{}{}, &out)
	return out, err
}

// ApproveHypervisor calls ApproveHypervisor.
func (rc *rpcClient) ApproveHypervisor(sel string) (cipher.PubKey, error) {
	var out cipher.PubKey
	err := rc.Call("ApproveHypervisor", &sel, &out)
	return out, err
}

// NewPairCode calls NewPairCode.
func (rc *rpcClient) NewPairCode(ttl time.Duration) (PairCode, error) {
	var out PairCode
	err := rc.Call("NewPairCode", &ttl, &out)
	return out, err
}

// RemoveHypervisor tears down a runtime-added hypervisor connection.
func (rc *rpcClient) RemoveHypervisor(pk cipher.PubKey) error {
	return rc.Call("RemoveHypervisor", &pk, &struct{}{})
}

// RemoveAllHypervisors tears down every runtime-added hypervisor
// connection. Returns the count disconnected.
func (rc *rpcClient) RemoveAllHypervisors() (int, error) {
	var out int
	err := rc.Call("RemoveAllHypervisors", &struct{}{}, &out)
	return out, err
}

// HypervisorNotice calls HypervisorNotice.
func (rc *rpcClient) HypervisorNotice() (string, error) {
	var out string
	err := rc.Call("HypervisorNotice", &struct{}{}, &out)
	return out, err
}

// SetHypervisorPassword changes the hypervisor UI admin password.
func (rc *rpcClient) SetHypervisorPassword(oldPassword, newPassword string) error {
	return rc.Call("SetHypervisorPassword", &HypervisorPasswordChangeIn{
		OldPassword: oldPassword,
		NewPassword: newPassword,
	}, &struct{}{})
}

// SetHypervisorPasswordForce sets the hypervisor UI admin password
// without the old one (reset / first-time set).
func (rc *rpcClient) SetHypervisorPasswordForce(newPassword string) error {
	return rc.Call("SetHypervisorPasswordForce", &HypervisorPasswordChangeIn{
		NewPassword: newPassword,
	}, &struct{}{})
}

// DmsgSetMinSessions updates the minimum DMSG session count.
func (rc *rpcClient) DmsgSetMinSessions(n int) error {
	return rc.Call("DmsgSetMinSessions", &n, &struct{}{})
}

// DmsgReconnect forces DMSG session reconnection.
func (rc *rpcClient) DmsgReconnect() (int, error) {
	var resp int
	err := rc.Call("DmsgReconnect", &struct{}{}, &resp)
	return resp, err
}

// TransportRPCCall proxies an RPC call to a remote visor over a transport.
// args is optional JSON-encoded RPC arguments.
func (rc *rpcClient) TransportRPCCall(remotePK cipher.PubKey, method string, args json.RawMessage) (json.RawMessage, error) {
	req := TransportRPCCallRequest{RemotePK: remotePK, Method: method, Args: args}
	var resp json.RawMessage
	if err := rc.Call("TransportRPCCall", &req, &resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// HVListVisors returns summaries of all visors connected to this hypervisor.
func (rc *rpcClient) HVListVisors() ([]HVVisorEntry, error) {
	var out []HVVisorEntry
	if err := rc.Call("HVListVisors", &struct{}{}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// HVListDirectVisors returns summaries of visors DIRECTLY connected
// to this hypervisor (no sub-hypervisor merging).
func (rc *rpcClient) HVListDirectVisors() ([]HVVisorEntry, error) {
	var out []HVVisorEntry
	if err := rc.Call("HVListDirectVisors", &struct{}{}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// HVListVisorsTree returns the structured tree of hypervisor sections
// (local + direct sub-hypervisors, depth 2).
func (rc *rpcClient) HVListVisorsTree() (*HVVisorTree, error) {
	var out HVVisorTree
	if err := rc.Call("HVListVisorsTree", &struct{}{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVVisorSummary returns a detailed summary of a specific remote visor.
func (rc *rpcClient) HVVisorSummary(pk cipher.PubKey) (*Summary, error) {
	var out Summary
	if err := rc.Call("HVVisorSummary", &pk, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVStartApp starts an app on a remote visor.
func (rc *rpcClient) HVStartApp(pk cipher.PubKey, appName string) error {
	return rc.Call("HVStartApp", &HVAppArgs{PK: pk, AppName: appName}, &struct{}{})
}

// HVStopApp stops an app on a remote visor.
func (rc *rpcClient) HVStopApp(pk cipher.PubKey, appName string) error {
	return rc.Call("HVStopApp", &HVAppArgs{PK: pk, AppName: appName}, &struct{}{})
}

// HVAppCatalog lists the apps a remote visor can run.
func (rc *rpcClient) HVAppCatalog(pk cipher.PubKey) ([]CatalogEntry, error) {
	var out []CatalogEntry
	err := rc.Call("HVAppCatalog", &pk, &out)
	return out, err
}

// HVAddApp adds an app entry to a remote visor.
func (rc *rpcClient) HVAddApp(pk cipher.PubKey, appName, binaryName string) error {
	return rc.Call("HVAddApp", &HVAddAppArgs{PK: pk, AppName: appName, BinaryName: binaryName}, &struct{}{})
}

// HVSetMinHops sets min_hops on a remote visor.
func (rc *rpcClient) HVSetMinHops(pk cipher.PubKey, hops uint16) error {
	return rc.Call("HVSetMinHops", &HVMinHopsArgs{PK: pk, Hops: hops}, &struct{}{})
}

// HVSetRewardAddress sets the reward address on a remote visor.
func (rc *rpcClient) HVSetRewardAddress(pk cipher.PubKey, addr string) (string, error) {
	var out string
	if err := rc.Call("HVSetRewardAddress", &HVRewardArgs{PK: pk, Addr: addr}, &out); err != nil {
		return "", err
	}
	return out, nil
}

// HVRemoveTransport deletes a transport on a remote visor.
func (rc *rpcClient) HVRemoveTransport(pk cipher.PubKey, tid uuid.UUID) error {
	return rc.Call("HVRemoveTransport", &HVTransportArgs{PK: pk, TID: tid}, &struct{}{})
}

// HVRemoveRoutingRule deletes a routing rule on a remote visor.
func (rc *rpcClient) HVRemoveRoutingRule(pk cipher.PubKey, key routing.RouteID) error {
	return rc.Call("HVRemoveRoutingRule", &HVRoutingRuleArgs{PK: pk, Key: key}, &struct{}{})
}

// HVAddTransport creates a transport on a remote visor.
func (rc *rpcClient) HVAddTransport(pk, remote cipher.PubKey, tpType, label string, timeout time.Duration) (*TransportSummary, error) {
	var out TransportSummary
	if err := rc.Call("HVAddTransport", &HVAddTransportArgs{
		PK:      pk,
		Remote:  remote,
		TpType:  tpType,
		Label:   label,
		Timeout: timeout,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVSetPublicAutoconnect toggles public_autoconnect on a remote visor.
func (rc *rpcClient) HVSetPublicAutoconnect(pk cipher.PubKey, enable bool) error {
	return rc.Call("HVSetPublicAutoconnect", &HVAutoconnectArgs{PK: pk, Enable: enable}, &struct{}{})
}

// HVSetCalculateRoutes toggles calculate_routes on a remote visor.
func (rc *rpcClient) HVSetCalculateRoutes(pk cipher.PubKey, enable bool) error {
	return rc.Call("HVSetCalculateRoutes", &HVCalcRoutesArgs{PK: pk, Enable: enable}, &struct{}{})
}

// HVReload reloads a remote visor.
func (rc *rpcClient) HVReload(pk cipher.PubKey) error {
	return rc.Call("HVReload", &pk, &struct{}{})
}

// HVShutdown shuts down a remote visor.
func (rc *rpcClient) HVShutdown(pk cipher.PubKey) error {
	return rc.Call("HVShutdown", &pk, &struct{}{})
}

// HVServiceHealth returns deployment service health for a remote visor.
func (rc *rpcClient) HVServiceHealth(pk cipher.PubKey) ([]ServiceHealthEntry, error) {
	var out []ServiceHealthEntry
	if err := rc.Call("HVServiceHealth", &pk, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// HVHostStats returns the host stats of a visor this hypervisor manages,
// directly or through a sub-hypervisor.
func (rc *rpcClient) HVHostStats(pk cipher.PubKey) (*HostStatsInfo, error) {
	var out HostStatsInfo
	if err := rc.Call("HVHostStats", &pk, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVDmsgSessions reads the per-client dmsg sessions snapshot from a remote visor.
func (rc *rpcClient) HVDmsgSessions(pk cipher.PubKey) (*DmsgClientSessions, error) {
	var out DmsgClientSessions
	if err := rc.Call("HVDmsgSessions", &pk, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVDmsgConnectAll triggers connect-all on a remote visor.
func (rc *rpcClient) HVDmsgConnectAll(pk cipher.PubKey) (*DmsgConnectAllResult, error) {
	var out DmsgConnectAllResult
	if err := rc.Call("HVDmsgConnectAll", &pk, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVSetDmsgSessionsCount persists sessions_count and triggers connect-all on a remote visor.
func (rc *rpcClient) HVSetDmsgSessionsCount(pk cipher.PubKey, count int) (*DmsgConnectAllResult, error) {
	var out DmsgConnectAllResult
	if err := rc.Call("HVSetDmsgSessionsCount", &HVDmsgSessionsArgs{PK: pk, Count: count}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVLogsSince fetches recent app logs from a remote visor.
func (rc *rpcClient) HVLogsSince(pk cipher.PubKey, since time.Time, appName string) ([]string, error) {
	var out []string
	if err := rc.Call("HVLogsSince", &HVLogsArgs{PK: pk, Since: since, AppName: appName}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// HVSetAutoStart toggles autostart for an app on a remote visor.
func (rc *rpcClient) HVSetAutoStart(pk cipher.PubKey, appName string, autostart bool) error {
	return rc.Call("HVSetAutoStart", &HVAutostartArgs{PK: pk, AppName: appName, Autostart: autostart}, &struct{}{})
}

// HVEmbeddedProxies returns embedded resolving proxy status from a remote visor.
func (rc *rpcClient) HVEmbeddedProxies(pk cipher.PubKey) (*EmbeddedProxiesStatus, error) {
	var out EmbeddedProxiesStatus
	if err := rc.Call("HVEmbeddedProxies", &pk, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HVSetEmbeddedProxyEnabled flips a resolver on or off on a remote visor.
func (rc *rpcClient) HVSetEmbeddedProxyEnabled(pk cipher.PubKey, kind string, enable bool) error {
	return rc.Call("HVSetEmbeddedProxyEnabled", &HVProxyArgs{PK: pk, Kind: kind, Enable: enable}, &struct{}{})
}

// HVSetEmbeddedProxyUpstream sets a resolver's SOCKS5 fallthrough on a remote visor.
func (rc *rpcClient) HVSetEmbeddedProxyUpstream(pk cipher.PubKey, kind, addr string) error {
	return rc.Call("HVSetEmbeddedProxyUpstream", &HVProxyArgs{PK: pk, Kind: kind, Addr: addr}, &struct{}{})
}

// HVListTCPPorts returns skynet TCP ports on a remote visor.
func (rc *rpcClient) HVListTCPPorts(pk cipher.PubKey) ([]int, error) {
	var out []int
	if err := rc.Call("HVListTCPPorts", &pk, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// HVRegisterTCPPort registers a skynet TCP port on a remote visor.
func (rc *rpcClient) HVRegisterTCPPort(pk cipher.PubKey, port int) error {
	return rc.Call("HVRegisterTCPPort", &HVTCPPortArgs{PK: pk, Port: port}, &struct{}{})
}

// HVDeregisterTCPPort deregisters a skynet TCP port on a remote visor.
func (rc *rpcClient) HVDeregisterTCPPort(pk cipher.PubKey, port int) error {
	return rc.Call("HVDeregisterTCPPort", &HVTCPPortArgs{PK: pk, Port: port}, &struct{}{})
}

// HVListForwardedPorts returns forwarded ports on a remote visor.
func (rc *rpcClient) HVListForwardedPorts(pk cipher.PubKey) ([]ForwardedPort, error) {
	var out []ForwardedPort
	if err := rc.Call("HVListForwardedPorts", &pk, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// HVRegisterForwardedPort registers a forwarded port on a remote visor.
func (rc *rpcClient) HVRegisterForwardedPort(pk cipher.PubKey, p ForwardedPort) error {
	return rc.Call("HVRegisterForwardedPort", &HVForwardedPortArgs{PK: pk, Port: p}, &struct{}{})
}

// HVUpdateForwardedPort updates a forwarded port on a remote visor.
func (rc *rpcClient) HVUpdateForwardedPort(pk cipher.PubKey, p ForwardedPort) error {
	return rc.Call("HVUpdateForwardedPort", &HVForwardedPortArgs{PK: pk, Port: p}, &struct{}{})
}

// CheckAREntry checks if a PK is registered in the address resolver.
func (rc *rpcClient) CheckAREntry(pk string) ([]string, error) {
	var resp []string
	err := rc.Call("CheckAREntry", &pk, &resp)
	return resp, err
}

// ARSelfInfo returns the visor's own AR registration.
func (rc *rpcClient) ARSelfInfo() (*ARSelfRegistration, error) {
	var resp ARSelfRegistration
	if err := rc.Call("ARSelfInfo", &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// AppDirectStreams calls AppDirectStreams.
func (rc *rpcClient) AppDirectStreams(appName string) ([]transport.VStreamInfo, error) {
	var infos []transport.VStreamInfo
	err := rc.Call("AppDirectStreams", &appName, &infos)
	return infos, err
}

// MailStatus calls MailStatus.
func (rc *rpcClient) MailStatus() (*MailStatus, error) {
	var out MailStatus
	err := rc.Call("MailStatus", &struct{}{}, &out)
	return &out, err
}

// MailList calls MailList.
func (rc *rpcClient) MailList(folder string) ([]skymail.Summary, error) {
	var out []skymail.Summary
	err := rc.Call("MailList", &folder, &out)
	return out, err
}

// MailRead calls MailRead.
func (rc *rpcClient) MailRead(folder, id string) (*skymail.Rendered, error) {
	var out skymail.Rendered
	err := rc.Call("MailRead", &MailMessageRequest{Folder: folder, ID: id}, &out)
	return &out, err
}

// MailRaw calls MailRaw.
func (rc *rpcClient) MailRaw(folder, id string) ([]byte, error) {
	var out []byte
	err := rc.Call("MailRaw", &MailMessageRequest{Folder: folder, ID: id}, &out)
	return out, err
}

// MailSend calls MailSend.
func (rc *rpcClient) MailSend(msg skymail.Outgoing) (*skymail.SendResult, error) {
	var out skymail.SendResult
	err := rc.Call("MailSend", &msg, &out)
	return &out, err
}

// MailDelete calls MailDelete.
func (rc *rpcClient) MailDelete(folder, id string) error {
	return rc.Call("MailDelete", &MailMessageRequest{Folder: folder, ID: id}, &struct{}{})
}

// MailMarkUnread calls MailMarkUnread.
func (rc *rpcClient) MailMarkUnread(folder, id string) error {
	return rc.Call("MailMarkUnread", &MailMessageRequest{Folder: folder, ID: id}, &struct{}{})
}

// MailRetry calls MailRetry.
func (rc *rpcClient) MailRetry(id string) error {
	return rc.Call("MailRetry", &id, &struct{}{})
}

// MailSetWhitelist calls MailSetWhitelist.
func (rc *rpcClient) MailSetWhitelist(pks []cipher.PubKey) error {
	return rc.Call("MailSetWhitelist", &pks, &struct{}{})
}

// MailAttachment calls MailAttachment.
func (rc *rpcClient) MailAttachment(folder, id string, n int) (*skymail.AttachmentData, error) {
	var out skymail.AttachmentData
	err := rc.Call("MailAttachment", &MailAttachmentRequest{Folder: folder, ID: id, N: n}, &out)
	return &out, err
}

// MailSetSettings calls MailSetSettings.
func (rc *rpcClient) MailSetSettings(u MailSettingsUpdate) error {
	w := u.Wire()
	return rc.Call("MailSetSettings", &w, &struct{}{})
}

// EmbeddedServiceControl stops, starts or restarts an embedded service.
func (rc *rpcClient) EmbeddedServiceControl(name, action string) error {
	return rc.Call("EmbeddedServiceControl", &EmbeddedServiceControlArgs{Name: name, Action: action}, &struct{}{})
}

// HostBridgeConnect implements API.
func (rc *rpcClient) HostBridgeConnect(url string) error {
	return rc.Call("HostBridgeConnect", &url, &struct{}{})
}

// HostBridgeDisconnect implements API.
func (rc *rpcClient) HostBridgeDisconnect() error {
	return rc.Call("HostBridgeDisconnect", &struct{}{}, &struct{}{})
}

// HostBridgeStatus implements API.
func (rc *rpcClient) HostBridgeStatus() (HostBridgeStatus, error) {
	var out HostBridgeStatus
	err := rc.Call("HostBridgeStatus", &struct{}{}, &out)
	return out, err
}

// HostBridgeForward implements API.
func (rc *rpcClient) HostBridgeForward(host, local string) (HostBridgeForward, error) {
	var out HostBridgeForward
	err := rc.Call("HostBridgeForward", &HostBridgeForwardArgs{Host: host, Local: local}, &out)
	return out, err
}

// HostBridgeUnforward implements API.
func (rc *rpcClient) HostBridgeUnforward(host string) error {
	return rc.Call("HostBridgeUnforward", &host, &struct{}{})
}

// RewardAddressExposure implements API.
func (rc *rpcClient) RewardAddressExposure(addr string) (e rewardconfig.AddressExposure, err error) {
	err = rc.Call("RewardAddressExposure", &addr, &e)
	return e, err
}

// ContactsList calls ContactsList.
func (rc *rpcClient) ContactsList() ([]contacts.Contact, error) {
	var out []contacts.Contact
	err := rc.Call("ContactsList", &struct{}{}, &out)
	return out, err
}

// ContactsPut calls ContactsPut.
func (rc *rpcClient) ContactsPut(c contacts.Contact) (*contacts.Contact, error) {
	var out contacts.Contact
	err := rc.Call("ContactsPut", &c, &out)
	return &out, err
}

// ContactsDelete calls ContactsDelete.
func (rc *rpcClient) ContactsDelete(uid string) error {
	return rc.Call("ContactsDelete", &uid, &struct{}{})
}

// ContactsImport calls ContactsImport.
func (rc *rpcClient) ContactsImport(vcf []byte) (int, error) {
	var n int
	err := rc.Call("ContactsImport", &vcf, &n)
	return n, err
}

// ContactsExport calls ContactsExport.
func (rc *rpcClient) ContactsExport() ([]byte, error) {
	var out []byte
	err := rc.Call("ContactsExport", &struct{}{}, &out)
	return out, err
}

// NetworkMoved makes the visor refresh what it advertises about its network.
func (rc *rpcClient) NetworkMoved(reason string) error {
	return rc.Call("NetworkMoved", &reason, &struct{}{})
}

// NetworkSet changes the network policy live. gob drops an empty slice, so a
// list being cleared travels as [""], which the visor drops.
func (rc *rpcClient) NetworkSet(in NetworkSettings) error {
	for _, l := range []**[]string{&in.Allow, &in.Deny, &in.MeteredInterfaces} {
		if *l != nil && len(**l) == 0 {
			*l = &[]string{""}
		}
	}
	return rc.Call("NetworkSet", &in, &struct{}{})
}

// NetworkEvent reports a network change or metered flag to the visor.
func (rc *rpcClient) NetworkEvent(ev NetworkEvent) error {
	if ev.Metered != nil {
		ev.MeteredText = strconv.FormatBool(*ev.Metered)
	}
	return rc.Call("NetworkEvent", &ev, &struct{}{})
}

// DmsgAsyncStatus calls DmsgAsyncStatus.
func (rc *rpcClient) DmsgAsyncStatus() (*DmsgAsyncStatus, error) {
	var out DmsgAsyncStatus
	err := rc.Call("DmsgAsyncStatus", &struct{}{}, &out)
	return &out, err
}

// DmsgAsyncSend calls DmsgAsyncSend.
func (rc *rpcClient) DmsgAsyncSend(req DmsgAsyncSendRequest) (*DmsgAsyncSendResult, error) {
	var out DmsgAsyncSendResult
	err := rc.Call("DmsgAsyncSend", &req, &out)
	return &out, err
}

// DmsgAsyncTake calls DmsgAsyncTake.
func (rc *rpcClient) DmsgAsyncTake(ports []uint16) ([]dmsgasync.Message, error) {
	var out []dmsgasync.Message
	err := rc.Call("DmsgAsyncTake", &ports, &out)
	return out, err
}

// DmsgAsyncSync calls DmsgAsyncSync.
func (rc *rpcClient) DmsgAsyncSync() error {
	return rc.Call("DmsgAsyncSync", &struct{}{}, &struct{}{})
}

// DmsgAsyncSettings calls DmsgAsyncSettings.
func (rc *rpcClient) DmsgAsyncSettings() (*DmsgAsyncSettings, error) {
	var out DmsgAsyncSettings
	err := rc.Call("DmsgAsyncSettings", &struct{}{}, &out)
	return &out, err
}

// DmsgAsyncSetSettings calls DmsgAsyncSetSettings.
func (rc *rpcClient) DmsgAsyncSetSettings(kv map[string]string) error {
	return rc.Call("DmsgAsyncSetSettings", &kv, &struct{}{})
}

// HVForgetVisor drops an offline visor from the hypervisor's remembered list.
func (rc *rpcClient) HVForgetVisor(pk cipher.PubKey) error {
	return rc.Call("HVForgetVisor", &pk, &struct{}{})
}

// HVVisorHostnames lists the hostnames of the visors attached to the hypervisor.
func (rc *rpcClient) HVVisorHostnames() ([]VisorHostname, error) {
	var out []VisorHostname
	err := rc.Call("HVVisorHostnames", &struct{}{}, &out)
	return out, err
}
