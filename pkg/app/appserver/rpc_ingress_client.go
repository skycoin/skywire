// Package appserver pkg/app/appserver/rpc_ingress_client.go c2-vis-appsvc
package appserver

import (
	"fmt"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
)

//go:generate mockery --name RPCIngressClient --case underscore --inpackage

// RPCIngressClient describes RPC interface to communicate with the server.
type RPCIngressClient interface {
	SetDetailedStatus(status string) error
	SetOTP(otp string) error
	// Notify publishes a user-facing notification to the visor's
	// notification hub. The visor overwrites the App field from the calling
	// proc's identity, so it may be left empty.
	Notify(n NotifyReq) error
	SetConnectionDuration(dur int64) error
	SetError(appErr string) error
	SetAppPort(appPort routing.Port) error
	// ProxyStatus fetches the visor-built rich read-only status snapshot for
	// this app (per-leg mux telemetry, recent logs, route/transport events).
	// An empty snapshot (no error) means the visor has no data; the caller
	// then renders its own local view.
	ProxyStatus() (proxystatus.Snapshot, error)
	// LocalServices lists the in-process services on this app's own visor that
	// it can dial over this same data plane — the resolving proxies, each with
	// the hostname suffixes it answers for.
	LocalServices() ([]appnet.LocalService, error)
	// ContactNames fetches the visor contact book as key hex to name. Empty
	// when this app may not read it.
	ContactNames() (map[string]string, error)
	// ContactResolverNames fetches the contacts as resolver names. Empty when
	// this app may not read them.
	ContactResolverNames() (map[string]contacts.NamedVisor, error)
	// MailSeal, MailOpen and MailHostInfo are the mailbox app's calls; the
	// visor keeps its key and answers them only for that app (mail_host.go).
	MailSeal(msg []byte, rcpt cipher.PubKey) ([]byte, error)
	MailOpen(body []byte) ([]byte, cipher.PubKey, error)
	MailHostInfo() (MailHostInfo, error)
	MailPark(rcpt cipher.PubKey, env []byte, ref string) (cipher.PubKey, error)
	MailUnpark() ([]ParkedMail, error)
	MailAck(refs []ParkedRef) error
	// ChatPark, ChatUnpark and ChatAck are the skychat app's calls (chat_host.go).
	ChatPark(rcpt cipher.PubKey, msg []byte, ref string) (cipher.PubKey, error)
	ChatUnpark() ([]ParkedChat, error)
	ChatAck(refs []ParkedRef) error
	// ChatContactSave and ChatContactForget edit the visor contact book.
	ChatContactSave(pk cipher.PubKey, name string) (bool, error)
	ChatContactForget(pk cipher.PubKey) error
	Dial(remote appnet.Addr) (connID uint16, localPort routing.Port, err error)
	// DialWithOptions asks the server to dial req.Addr with the per-call
	// options req carries — mux route counts, min-hops (symmetric and
	// per-direction), the direct-transport shortcut, multi-tunnel
	// diversification and its disjoint requirement, and the tunnel's role
	// label. See DialOptionsReq for each field. A req with nothing explicit
	// set (DialOptionsReq.Explicit) is equivalent to plain Dial.
	//
	// It takes the request struct rather than a positional list because the
	// option set grows: every new dial option used to mean a new parameter on
	// this method, its mock and every call site.
	DialWithOptions(req DialOptionsReq) (connID uint16, localPort routing.Port, err error)
	// NoteMuxEvent records a TUNNEL event the app decided — a standby tunnel
	// promoted, an active one parked, a dead one retired — on the route group
	// the app dialed from req.LocalPort, and re-labels that group's tunnel
	// role. See NoteMuxEventReq.
	NoteMuxEvent(req NoteMuxEventReq) error
	// GrowMux asks the visor to widen the tunnel the app dialed from
	// req.LocalPort by req.Legs mux legs, built on the routes of the app's own
	// STANDBY tunnels to the same exit. Returns how many legs were added.
	GrowMux(req GrowMuxReq) (int, error)
	// AppSettings polls the visor for this app's live tuning knobs, reporting
	// the version the app currently has installed. See AppSettingsResp.
	AppSettings(req AppSettingsReq) (AppSettingsResp, error)
	Listen(local appnet.Addr) (uint16, error)
	Accept(lisID uint16) (connID uint16, remote appnet.Addr, err error)
	Write(connID uint16, b []byte) (int, error)
	Read(connID uint16, b []byte) (int, error)
	CloseConn(id uint16) error
	CloseListener(id uint16) error
	SetDeadline(connID uint16, d time.Time) error
	SetReadDeadline(connID uint16, d time.Time) error
	SetWriteDeadline(connID uint16, d time.Time) error
}

// rpcIngressClient implements `RPCIngressClient`.
type rpcIngressClient struct {
	rpc     *rpc.Client
	procKey appcommon.ProcKey
}

// NewRPCIngressClient constructs new `rpcIngressClient`.
func NewRPCIngressClient(rpc *rpc.Client, procKey appcommon.ProcKey) RPCIngressClient {
	return &rpcIngressClient{
		rpc:     rpc,
		procKey: procKey,
	}
}

// SetDetailedStatus sets detailed status of an app.
func (c *rpcIngressClient) SetDetailedStatus(status string) error {
	return c.rpc.Call(c.formatMethod("SetDetailedStatus"), &status, nil)
}

// SetOTP sets the current one-time code of an app that gates its own UI.
func (c *rpcIngressClient) SetOTP(otp string) error {
	return c.rpc.Call(c.formatMethod("SetOTP"), &otp, nil)
}

// Notify publishes a user-facing notification to the visor's notification hub.
func (c *rpcIngressClient) Notify(n NotifyReq) error {
	return c.rpc.Call(c.formatMethod("Notify"), &n, nil)
}

// SetConnectionDuration sets the connection duration for an app
func (c *rpcIngressClient) SetConnectionDuration(dur int64) error {
	return c.rpc.Call(c.formatMethod("SetConnectionDuration"), dur, nil)
}

// SetError sets error of an app.
func (c *rpcIngressClient) SetError(appErr string) error {
	return c.rpc.Call(c.formatMethod("SetError"), &appErr, nil)
}

// SetAppPort sets port of an app.
func (c *rpcIngressClient) SetAppPort(port routing.Port) error {
	return c.rpc.Call(c.formatMethod("SetAppPort"), &port, nil)
}

// LocalServices asks the visor which in-process services this app can reach
// on its own PK, with the hostname suffixes each answers for.
func (c *rpcIngressClient) LocalServices() ([]appnet.LocalService, error) {
	var resp []appnet.LocalService
	if err := c.rpc.Call(c.formatMethod("LocalServices"), &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// ContactResolverNames asks the visor for its contacts as resolver names.
func (c *rpcIngressClient) ContactResolverNames() (map[string]contacts.NamedVisor, error) {
	var resp map[string]contacts.NamedVisor
	if err := c.rpc.Call(c.formatMethod("ContactResolverNames"), &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// ContactNames asks the visor for its contact book names.
func (c *rpcIngressClient) ContactNames() (map[string]string, error) {
	var resp map[string]string
	if err := c.rpc.Call(c.formatMethod("ContactNames"), &struct{}{}, &resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// ProxyStatus sends `ProxyStatus` command to the server.
func (c *rpcIngressClient) ProxyStatus() (proxystatus.Snapshot, error) {
	var resp proxystatus.Snapshot
	if err := c.rpc.Call(c.formatMethod("ProxyStatus"), &struct{}{}, &resp); err != nil {
		return proxystatus.Snapshot{}, err
	}
	return resp, nil
}

// RPCErr is used to preserve the type of the errors we return via RPC
type RPCErr struct {
	Err string
}

func (e RPCErr) Error() string {
	return e.Err
}

// Dial sends `Dial` command to the server.
func (c *rpcIngressClient) Dial(remote appnet.Addr) (connID uint16, localPort routing.Port, err error) {
	var resp DialResp
	if err := c.rpc.Call(c.formatMethod("Dial"), &remote, &resp); err != nil {
		return 0, 0, RPCErr{err.Error()}
	}

	return resp.ConnID, resp.LocalPort, nil
}

// DialWithOptions sends `DialWithOptions` command to the server.
// A request with nothing explicit set falls through to plain Dial semantics on
// the server side (no extra round-trip cost beyond the slightly larger request).
func (c *rpcIngressClient) DialWithOptions(req DialOptionsReq) (connID uint16, localPort routing.Port, err error) {
	var resp DialResp
	if err := c.rpc.Call(c.formatMethod("DialWithOptions"), &req, &resp); err != nil {
		return 0, 0, RPCErr{err.Error()}
	}

	return resp.ConnID, resp.LocalPort, nil
}

// NoteMuxEvent sends `NoteMuxEvent` command to the server.
func (c *rpcIngressClient) NoteMuxEvent(req NoteMuxEventReq) error {
	return c.rpc.Call(c.formatMethod("NoteMuxEvent"), &req, nil)
}

// GrowMux sends `GrowMux` command to the server.
func (c *rpcIngressClient) GrowMux(req GrowMuxReq) (int, error) {
	var added int
	if err := c.rpc.Call(c.formatMethod("GrowMux"), &req, &added); err != nil {
		return 0, err
	}
	return added, nil
}

// AppSettings sends `AppSettings` command to the server.
func (c *rpcIngressClient) AppSettings(req AppSettingsReq) (AppSettingsResp, error) {
	var resp AppSettingsResp
	if err := c.rpc.Call(c.formatMethod("AppSettings"), &req, &resp); err != nil {
		return AppSettingsResp{}, err
	}
	return resp, nil
}

// Listen sends `Listen` command to the server.
func (c *rpcIngressClient) Listen(local appnet.Addr) (uint16, error) {
	var lisID uint16
	if err := c.rpc.Call(c.formatMethod("Listen"), &local, &lisID); err != nil {
		return 0, err
	}

	return lisID, nil
}

// Accept sends `Accept` command to the server.
func (c *rpcIngressClient) Accept(lisID uint16) (connID uint16, remote appnet.Addr, err error) {
	var acceptResp AcceptResp
	if err := c.rpc.Call(c.formatMethod("Accept"), &lisID, &acceptResp); err != nil {
		return 0, appnet.Addr{}, err
	}

	return acceptResp.ConnID, acceptResp.Remote, nil
}

// Write sends `Write` command to the server.
func (c *rpcIngressClient) Write(connID uint16, b []byte) (int, error) {
	req := WriteReq{
		ConnID: connID,
		B:      b,
	}

	var resp WriteResp
	if err := c.rpc.Call(c.formatMethod("Write"), &req, &resp); err != nil {
		return 0, err
	}

	return resp.N, resp.Err.ToError()
}

// Read sends `Read` command to the server.
func (c *rpcIngressClient) Read(connID uint16, b []byte) (int, error) {
	req := ReadReq{
		ConnID: connID,
		BufLen: len(b),
	}

	var resp ReadResp
	if err := c.rpc.Call(c.formatMethod("Read"), &req, &resp); err != nil {
		return 0, err
	}

	if resp.N != 0 {
		copy(b[:resp.N], resp.B[:resp.N])
	}

	return resp.N, resp.Err.ToError()
}

// CloseConn sends `CloseConn` command to the server.
func (c *rpcIngressClient) CloseConn(id uint16) error {
	return c.rpc.Call(c.formatMethod("CloseConn"), &id, nil)
}

// CloseListener sends `CloseListener` command to the server.
func (c *rpcIngressClient) CloseListener(id uint16) error {
	return c.rpc.Call(c.formatMethod("CloseListener"), &id, nil)
}

// SetDeadline sends `SetDeadline` command to the server.
func (c *rpcIngressClient) SetDeadline(id uint16, t time.Time) error {
	req := DeadlineReq{
		ConnID:   id,
		Deadline: t,
	}

	return c.rpc.Call(c.formatMethod("SetDeadline"), &req, nil)
}

// SetReadDeadline sends `SetReadDeadline` command to the server.
func (c *rpcIngressClient) SetReadDeadline(id uint16, t time.Time) error {
	req := DeadlineReq{
		ConnID:   id,
		Deadline: t,
	}

	return c.rpc.Call(c.formatMethod("SetReadDeadline"), &req, nil)
}

// SetWriteDeadline sends `SetWriteDeadline` command to the server.
func (c *rpcIngressClient) SetWriteDeadline(id uint16, t time.Time) error {
	req := DeadlineReq{
		ConnID:   id,
		Deadline: t,
	}

	return c.rpc.Call(c.formatMethod("SetWriteDeadline"), &req, nil)
}

// formatMethod formats complete RPC method signature.
func (c *rpcIngressClient) formatMethod(method string) string {
	const methodFmt = "%s.%s"
	return fmt.Sprintf(methodFmt, c.procKey.String(), method)
}
