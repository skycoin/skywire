// Package app pkg/app/client.go c2-vis-appsvc
package app

import (
	"errors"
	"io"
	"net"
	"os"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appevent"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/idmanager"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
)

// Client is used by skywire apps.
type Client struct {
	log     logging.FieldLogger
	conf    appcommon.ProcConfig
	rpcC    appserver.RPCIngressClient
	lm      *idmanager.Manager // contains listeners associated with their IDs
	cm      *idmanager.Manager // contains connections associated with their IDs
	closers []io.Closer        // additional things to close on close
}

// NewClient creates a new Client, panicking on any error.
func NewClient(eventSubs *appevent.Subscriber) *Client {
	log := logging.New()
	log.SetOutput(os.Stderr)
	// Use same formatter as visor for consistent log output
	log.SetFormatter(&logging.TextFormatter{
		FullTimestamp:      true,
		AlwaysQuoteStrings: true,
		QuoteEmptyFields:   true,
		ForceFormatting:    true,
		DisableColors:      false,
		ForceColors:        true,
		TimestampFormat:    "2006-01-02T15:04:05.0000Z07:00",
	})

	conf, err := appcommon.ProcConfigFromEnv()
	if err != nil {
		log.WithError(err).Fatal("Failed to obtain proc config.")
	}
	// Add app name to logger for identification (uses _module key for bracket display)
	var appLog logging.FieldLogger = log.WithField("_module", conf.AppName)
	// An in-process app has no stderr pipe, so take the logger the proc manager published
	// under our ProcKey. External apps find none and use stderr.
	if plog := appcommon.GetInProcessLogger(conf.ProcKey); plog != nil {
		appLog = plog
	}
	client, err := NewClientFromConfig(appLog, conf, eventSubs)
	if err != nil {
		log.WithError(err).Panic("Failed to create app client.")
	}
	return client
}

// NewClientFromConfig creates a new client from a given proc config.
func NewClientFromConfig(log logging.FieldLogger, conf appcommon.ProcConfig, subs *appevent.Subscriber) (*Client, error) {
	conn, closers, err := appevent.DoReqHandshake(conf, subs)
	if err != nil {
		return nil, err
	}

	return &Client{
		log:     log,
		conf:    conf,
		rpcC:    appserver.NewRPCIngressClient(rpc.NewClient(conn), conf.ProcKey),
		lm:      idmanager.New(),
		cm:      idmanager.New(),
		closers: closers,
	}, nil
}

// Config returns the underlying proc config.
func (c *Client) Config() appcommon.ProcConfig {
	return c.conf
}

// Log returns the client's logger for apps to use for logging.
func (c *Client) Log() logging.FieldLogger {
	return c.log
}

// SetDetailedStatus sets detailed app status within the visor.
func (c *Client) SetDetailedStatus(status string) error {
	return c.rpcC.SetDetailedStatus(status)
}

// SetOTP publishes the app's one-time code to the visor, where an operator reads it on
// the auth-gated hypervisor app list.
func (c *Client) SetOTP(otp string) error {
	return c.rpcC.SetOTP(otp)
}

// SetConnectionDuration sets the detailed app connection duration within the visor.
func (c *Client) SetConnectionDuration(dur int64) error {
	return c.rpcC.SetConnectionDuration(dur)
}

// SetError sets app error within the visor.
func (c *Client) SetError(appErr string) error {
	return c.rpcC.SetError(appErr)
}

// SetAppPort sets app port within the visor.
func (c *Client) SetAppPort(appPort routing.Port) error {
	return c.rpcC.SetAppPort(appPort)
}

// NoteMuxEvent records a tunnel event on the route group dialed from localPort and
// re-labels its role. An empty role leaves it unchanged.
func (c *Client) NoteMuxEvent(localPort routing.Port, event, reason, role string) error {
	return c.rpcC.NoteMuxEvent(appserver.NoteMuxEventReq{
		LocalPort: localPort,
		Event:     event,
		Reason:    reason,
		Role:      role,
	})
}

// GrowMuxFromPool widens the tunnel dialed from localPort with legs from standby tunnels
// and returns how many were added. Fewer than asked is not an error.
func (c *Client) GrowMuxFromPool(localPort routing.Port, legs, minHops int) (int, error) {
	return c.rpcC.GrowMux(appserver.GrowMuxReq{
		LocalPort: localPort,
		Legs:      legs,
		MinHops:   minHops,
	})
}

// ProxyStatus fetches the visor's status snapshot for this app. An empty one with no
// error means the caller uses its own view.
func (c *Client) ProxyStatus() (proxystatus.Snapshot, error) {
	return c.rpcC.ProxyStatus()
}

// LocalServices lists the in-process services this app can dial on its visor's own PK.
// A nil receiver (standalone app) returns none.
func (c *Client) LocalServices() ([]appnet.LocalService, error) {
	if c == nil || c.rpcC == nil {
		return nil, nil
	}
	return c.rpcC.LocalServices()
}

// ContactNames returns the visor contact book as key hex to name, or nothing
// when this app may not read it. A nil receiver (no visor) reports nothing.
func (c *Client) ContactNames() (map[string]string, error) {
	if c == nil || c.rpcC == nil {
		return nil, nil
	}
	return c.rpcC.ContactNames()
}

// ContactResolverNames returns the visor's contacts as resolver names, label
// to visor and services, or nothing when this app may not read them.
func (c *Client) ContactResolverNames() (map[string]contacts.NamedVisor, error) {
	if c == nil || c.rpcC == nil {
		return nil, nil
	}
	return c.rpcC.ContactResolverNames()
}

// MailSeal asks the visor to seal msg for rcpt with its key. Only the mailbox
// app may.
func (c *Client) MailSeal(msg []byte, rcpt cipher.PubKey) ([]byte, error) {
	return c.rpcC.MailSeal(msg, rcpt)
}

// MailOpen asks the visor to open an envelope sealed to it. Only the mailbox
// app may.
func (c *Client) MailOpen(body []byte) ([]byte, cipher.PubKey, error) {
	return c.rpcC.MailOpen(body)
}

// MailHostInfo reports the visor state the mailbox app follows.
func (c *Client) MailHostInfo() (appserver.MailHostInfo, error) {
	return c.rpcC.MailHostInfo()
}

// MailPark asks the visor to park a sealed envelope for an offline recipient
// on its dmsg-async inbox hosts. Only the mailbox app may.
func (c *Client) MailPark(rcpt cipher.PubKey, env []byte, ref string) (cipher.PubKey, error) {
	return c.rpcC.MailPark(rcpt, env, ref)
}

// MailUnpark returns the mail parked for this visor, without removing it.
func (c *Client) MailUnpark() ([]appserver.ParkedMail, error) {
	return c.rpcC.MailUnpark()
}

// MailAck removes parked mail the mailbox took.
func (c *Client) MailAck(refs []appserver.ParkedRef) error {
	return c.rpcC.MailAck(refs)
}

// SetStatusOrLog sets the detailed status and logs any error. It is best-effort, and a
// nil receiver is a no-op for standalone apps.
func (c *Client) SetStatusOrLog(status appserver.AppDetailedStatus) {
	if c == nil {
		return
	}
	if err := c.SetDetailedStatus(string(status)); err != nil {
		c.Log().Errorf("Failed to set status %v: %v", status, err)
	}
}

// SetOTPOrLog publishes the one-time code and logs failure without the code. Nil-safe.
func (c *Client) SetOTPOrLog(otp string) {
	if c == nil {
		return
	}
	if err := c.SetOTP(otp); err != nil {
		c.Log().Errorf("Failed to publish OTP: %v", err)
	}
}

// Notify publishes a notification to the visor, which decides where it lands. The visor
// stamps App, so leave it empty.
func (c *Client) Notify(n appserver.NotifyReq) error {
	return c.rpcC.Notify(n)
}

// NotifyOrLog publishes a notification and logs failure without the untrusted body. It is
// nil-safe.
func (c *Client) NotifyOrLog(title, body, tag string) {
	if c == nil {
		return
	}
	if err := c.Notify(appserver.NotifyReq{Title: title, Body: body, Tag: tag}); err != nil {
		c.Log().Errorf("Failed to publish notification: %v", err)
	}
}

// SetErrorOrLog records an app error in the visor and logs a failure to record it.
// Nil-safe.
func (c *Client) SetErrorOrLog(appErr error) {
	if c == nil {
		return
	}
	if err := c.SetError(appErr.Error()); err != nil {
		c.Log().Errorf("Failed to set error %v: %v", appErr, err)
	}
}

// SetAppPortOrLog sets the routing port and logs any error. Nil-safe.
func (c *Client) SetAppPortOrLog(port routing.Port) {
	if c == nil {
		return
	}
	if err := c.SetAppPort(port); err != nil {
		c.Log().Errorf("Failed to set port %v: %v", port, err)
	}
}

// Dial dials the remote visor using `remote`.
func (c *Client) Dial(remote appnet.Addr) (net.Conn, error) {
	return c.dial(remote, nil)
}

// DialWithOptions dials remote with per-call options (see appserver.DialOptionsReq).
// opts.Addr is filled from remote, and Dial suits non-mux callers.
func (c *Client) DialWithOptions(remote appnet.Addr, opts appserver.DialOptionsReq) (net.Conn, error) {
	return c.dial(remote, &opts)
}

// dial uses rpcC.Dial when nothing explicit is set. Any explicit value, 1 included, sends
// DialWithOptions.
func (c *Client) dial(remote appnet.Addr, opts *appserver.DialOptionsReq) (net.Conn, error) {
	var (
		connID    uint16
		localPort routing.Port
		err       error
	)
	if opts != nil && opts.Explicit() {
		opts.Addr = remote
		connID, localPort, err = c.rpcC.DialWithOptions(*opts)
	} else {
		connID, localPort, err = c.rpcC.Dial(remote)
	}
	if err != nil {
		return nil, err
	}
	conn := &Conn{
		id:  connID,
		rpc: c.rpcC,
		local: appnet.Addr{
			Net:    remote.Net,
			PubKey: c.conf.VisorPK,
			Port:   localPort,
		},
		remote: remote,
	}

	conn.freeConnMx.Lock()

	free, err := c.cm.Add(connID, conn)

	if err != nil {
		conn.freeConnMx.Unlock()

		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.log.WithError(err).Error("Received unexpected error when closing conn.")
		}

		return nil, err
	}

	conn.freeConn = free

	conn.freeConnMx.Unlock()

	return conn, nil
}

// Listen listens on the specified `port` for the incoming connections.
func (c *Client) Listen(n appnet.Type, port routing.Port) (net.Listener, error) {
	local := appnet.Addr{
		Net:    n,
		PubKey: c.conf.VisorPK,
		Port:   port,
	}

	lisID, err := c.rpcC.Listen(local)
	if err != nil {
		return nil, err
	}

	listener := &Listener{
		log:  c.log,
		id:   lisID,
		rpc:  c.rpcC,
		addr: local,
		cm:   idmanager.New(),
	}

	listener.freeLisMx.Lock()

	freeLis, err := c.lm.Add(lisID, listener)
	if err != nil {
		listener.freeLisMx.Unlock()

		if err := listener.Close(); err != nil {
			c.log.WithError(err).Error("Unexpected error while closing listener.")
		}

		return nil, err
	}

	listener.freeLis = freeLis

	listener.freeLisMx.Unlock()

	return listener, nil
}

// Close closes client/server communication entirely. It closes all open
// listeners and connections.
func (c *Client) Close() {
	var (
		listeners []net.Listener
		conns     []net.Conn
	)

	// Fill listeners and connections.
	c.lm.DoRange(func(_ uint16, v any) bool {
		lis, err := idmanager.AssertListener(v)
		if err != nil {
			c.log.Error(err)
			return true
		}
		listeners = append(listeners, lis)
		return true
	})
	c.cm.DoRange(func(_ uint16, v any) bool {
		conn, err := idmanager.AssertConn(v)
		if err != nil {
			c.log.Error(err)
			return true
		}
		conns = append(conns, conn)
		return true
	})

	// Close everything.
	for _, lis := range listeners {
		if err := lis.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.log.WithError(err).Error("Error closing listener.")
		}
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.log.WithError(err).Error("Error closing conn.")
		}
	}
	for _, v := range c.closers {
		if err := v.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.log.WithError(err).Error("Error closing closer.")
		}
	}
}

// AppSettings polls for this app's live knobs with the applied version and highest op
// done. A knob absent from the set is at its default.
func (c *Client) AppSettings(applied, opsApplied uint64) (map[string]int64, map[string]string, []appserver.AppOp, uint64, error) {
	resp, err := c.rpcC.AppSettings(appserver.AppSettingsReq{Applied: applied, OpsApplied: opsApplied})
	if err != nil {
		return nil, nil, nil, applied, err
	}
	return resp.Values, resp.Text, resp.Ops, resp.Version, nil
}

// ChatPark asks the visor to seal msg for rcpt and park it on rcpt's
// dmsg-async inbox hosts. Only the skychat app may.
func (c *Client) ChatPark(rcpt cipher.PubKey, msg []byte, ref string) (cipher.PubKey, error) {
	return c.rpcC.ChatPark(rcpt, msg, ref)
}

// ChatUnpark returns the opened messages parked for this visor, without
// removing them.
func (c *Client) ChatUnpark() ([]appserver.ParkedChat, error) {
	return c.rpcC.ChatUnpark()
}

// ChatAck removes parked messages the skychat app took.
func (c *Client) ChatAck(refs []appserver.ParkedRef) error {
	return c.rpcC.ChatAck(refs)
}

// ChatContactSave puts pk in the visor contact book under name, unless a
// contact already holds it. added reports whether the book changed.
func (c *Client) ChatContactSave(pk cipher.PubKey, name string) (added bool, err error) {
	return c.rpcC.ChatContactSave(pk, name)
}

// ChatContactForget takes pk off the visor contact book.
func (c *Client) ChatContactForget(pk cipher.PubKey) error {
	return c.rpcC.ChatContactForget(pk)
}
