// Package appserver pkg/app/appserver/proc_manager.go c2-vis-appsvc
package appserver

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appdisc"
	"github.com/skycoin/skywire/pkg/app/appevent"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
)

//go:generate mockery --name ProcManager --case underscore --inpackage

const (
	// ProcStartTimeout represents the duration in which a proc should have started and connected with the app server.
	ProcStartTimeout = time.Second * 5
)

var (
	// ErrAppAlreadyStarted is returned when trying to run the already running app.
	ErrAppAlreadyStarted = errors.New("app already started")
	// ErrNoSuchApp is returned by ProcManager getters (ProcByName,
	// Wait, Stop, etc.) when no app is registered under the given
	// name. Exported so callers like the launcher's auto-restart
	// watcher can distinguish "proc exited" from "proc was
	// de-registered" without string-matching.
	ErrNoSuchApp = errors.New("no such app")

	// ErrClosed occurs when an action is called after proc manager is closed.
	ErrClosed = errors.New("proc manager is already closed")
)

// ProcManager allows to manage skywire applications.
type ProcManager interface {
	io.Closer
	Start(conf appcommon.ProcConfig) (appcommon.ProcID, error)
	Register(conf appcommon.ProcConfig) (appcommon.ProcKey, error)
	Deregister(key appcommon.ProcKey) error
	ProcByName(appName string) (*Proc, bool)
	SetError(appName, status string) error
	ErrorByName(appName string) (string, bool)
	Stop(appName string) error
	Wait(appName string) error
	Range(next func(appName string, proc *Proc) bool)
	Stats(appName string) (AppStats, error)
	SetDetailedStatus(appName, status string) error
	DetailedStatus(appName string) (string, error)
	GetAppPort(appName string) (routing.Port, error)
	// AppByPort is the inverse of GetAppPort: given a routing port,
	// returns the app name registered for that port. Used by the
	// router/setup-node layers to tag rg-scoped log entries with the
	// originating app, so 'cli proxy start --verbose' can scope to a
	// session.
	AppByPort(p routing.Port) (string, bool)
	ConnectionsSummary(appName string) ([]ConnectionSummary, error)
	Addr() net.Addr
	// SetProxyStatusFn wires the builder that turns an app name into the
	// visor's rich read-only status snapshot (per-leg mux telemetry, recent
	// logs, route/transport events). An app that serves its own reserved
	// status host (skysocks-client's status.skysocks) reaches it via the
	// ProxyStatus app RPC. Nil-safe: unset means ProxyStatus reports "no
	// snapshot" and the app renders its own local view.
	SetProxyStatusFn(fn func(appName string) (proxystatus.Snapshot, bool))
	// ProxyStatus returns the visor-built status snapshot for appName. ok is
	// false when no builder is wired (wasm/tests) or it has no data for the app.
	ProxyStatus(appName string) (proxystatus.Snapshot, bool)
	// SetContactNamesFn wires the read-only view of the visor's contact book
	// (key hex to name) that the ContactNames app RPC answers from. The fn
	// decides which apps may read it. Nil-safe: unset means no names.
	SetContactNamesFn(fn func(appName string) map[string]string)
	// ContactNames returns the contact book names appName may see, or nil.
	ContactNames(appName string) map[string]string
	// SetContactResolverNamesFn wires the contacts as resolver names (label to
	// visor and services) that the ContactResolverNames app RPC answers from.
	// The fn decides which apps may read them. Nil-safe: unset means no names.
	SetContactResolverNamesFn(fn func(appName string) map[string]contacts.NamedVisor)
	// ContactResolverNames returns the resolver names appName may see, or nil.
	ContactResolverNames(appName string) map[string]contacts.NamedVisor
	// SetMailHostFn wires what the visor does for its mailbox app (mail_host.go).
	// fn decides which app may use it. Nil-safe: unset means no app may.
	SetMailHostFn(fn func(appName string) MailHost)
	// MailHost returns the MailHost appName may use, or nil.
	MailHost(appName string) MailHost
	// SetChatHostFn wires what the visor does for its skychat app (chat_host.go).
	// fn decides which app may use it. Nil-safe: unset means no app may.
	SetChatHostFn(fn func(appName string) ChatHost)
	// ChatHost returns the ChatHost appName may use, or nil.
	ChatHost(appName string) ChatHost
	// SetAppSettings replaces the live tuning knobs held for an app — the
	// numeric map and the list map together — and returns the new version. The
	// set OUTLIVES the app process (the visor persists it); see app_settings.go.
	SetAppSettings(appName string, vals map[string]int64, text map[string]string) uint64
	// AppSettings answers the app POLLING for its knobs, recording the version
	// and the op sequence it reports having applied. Values are nil when applied
	// is already current; pending ops are returned on every poll until acked.
	AppSettings(appName string, applied, opsApplied uint64) (map[string]int64, map[string]string, []AppOp, uint64)
	// AppSettingsState reports the intended values, their version, and the
	// version the app last acknowledged — the CLI's pending/applied column.
	AppSettingsState(appName string) (map[string]int64, map[string]string, uint64, uint64)
	// QueueAppOp queues one edge-triggered instruction (AppOpCutTunnel) for an
	// app, returning its sequence. The app applies it on its next pull.
	QueueAppOp(appName, kind string, arg int64) uint64
	// AllAppSettings returns every app's intended set, for the visor to persist.
	AllAppSettings() (map[string]map[string]int64, map[string]map[string]string)
}

// procManager manages skywire applications. It implements `ProcManager`.
type procManager struct {
	mLog *logging.MasterLogger
	log  *logging.Logger

	lis     net.Listener
	conns   map[string]net.Conn
	connsMx sync.Mutex
	connsWG sync.WaitGroup

	discF      *appdisc.Factory
	procs      map[string]*Proc
	procsByKey map[appcommon.ProcKey]*Proc

	errors map[string]string
	// event broadcaster: broadcasts events to apps
	eb *appevent.Broadcaster

	// notifyHub receives user-facing notifications published by apps and
	// routes them to whatever sink can reach the user. Nil is valid and
	// means "drop them" — the browser wasm-visor and unit tests run that way.
	notifyHub NotificationHub

	mx   sync.RWMutex
	done chan struct{}

	logStorePath string

	// proxyStatusFn builds the visor's rich read-only status snapshot for an
	// app that serves its own reserved status host. Set once via
	// SetProxyStatusFn right after construction; nil is valid (wasm/tests).
	proxyStatusFn func(appName string) (proxystatus.Snapshot, bool)

	// contactNamesFn answers ContactNames. Set once via SetContactNamesFn; nil
	// is valid (wasm/tests).
	contactNamesFn func(appName string) map[string]string
	// contactResolverNamesFn answers ContactResolverNames; nil is valid.
	contactResolverNamesFn func(appName string) map[string]contacts.NamedVisor

	// mailHostFn answers the mail calls. Set once via SetMailHostFn; nil is
	// valid (wasm/tests).
	mailHostFn func(appName string) MailHost

	// chatHostFn answers the chat calls. Set once via SetChatHostFn; nil is
	// valid (wasm/tests).
	chatHostFn func(appName string) ChatHost

	// settings holds the live tuning knobs per app name, pulled by the app on
	// its own tick. Never nil after NewProcManager.
	settings *appSettings
}

// NewProcManager constructs `ProcManager`.
func NewProcManager(mLog *logging.MasterLogger, discF *appdisc.Factory, eb *appevent.Broadcaster,
	hub NotificationHub, addr, logStorePath string) (ProcManager, error) {
	if mLog == nil {
		mLog = logging.NewMasterLogger()
	}
	if discF == nil {
		discF = new(appdisc.Factory)
	}
	if eb == nil {
		eb = appevent.NewBroadcaster(mLog.PackageLogger("event_broadcaster"), time.Second)
	}

	// listenIngress is the TCP app-ingress listener on native builds, and nil on
	// TinyGo (a browser can't net.Listen; in-process apps use net.Pipe). serve(),
	// Addr() and Close() guard a nil listener.
	lis, err := listenIngress(addr)
	if err != nil {
		return nil, err
	}

	procM := &procManager{
		mLog:         mLog,
		log:          mLog.PackageLogger("proc_manager"),
		lis:          lis,
		conns:        make(map[string]net.Conn),
		discF:        discF,
		procs:        make(map[string]*Proc),
		procsByKey:   make(map[appcommon.ProcKey]*Proc),
		errors:       make(map[string]string),
		eb:           eb,
		notifyHub:    hub,
		done:         make(chan struct{}),
		logStorePath: logStorePath,
		settings:     newAppSettings(),
	}

	procM.connsWG.Go(func() {
		procM.serve()
	})

	return procM, nil
}

// acceptRetryPause keeps a lasting accept error, such as too many open files, from spinning.
const acceptRetryPause = 200 * time.Millisecond

func (m *procManager) serve() {
	// No TCP ingress listener (TinyGo/browser): in-process apps connect over
	// net.Pipe via InjectConn, not this accept loop.
	if m.lis == nil {
		return
	}

	defer func() {
		m.connsMx.Lock()
		for _, conn := range m.conns {
			_ = conn.Close() //nolint:errcheck
		}
		m.connsMx.Unlock()
	}()

	for {
		conn, err := m.lis.Accept()
		if err != nil {
			if isDone(m.done) {
				return
			}
			m.log.WithError(err).Debug("Failed to accept app conn, continuing")
			select {
			case <-m.done:
			case <-time.After(acceptRetryPause):
			}
			continue
		}
		key := conn.RemoteAddr().String()
		m.connsMx.Lock()
		m.conns[key] = conn
		m.connsMx.Unlock()

		m.connsWG.Add(1)
		go func(conn net.Conn, key string) {
			defer m.connsWG.Done()
			// Drop the map entry when this conn's handler returns. Without
			// this, m.conns accumulates one dead entry per app (re)connect
			// for the visor's lifetime — a slow leak under app-restart churn.
			defer func() {
				m.connsMx.Lock()
				delete(m.conns, key)
				m.connsMx.Unlock()
			}()

			if ok := m.handleConn(conn); !ok {
				if err := conn.Close(); err != nil {
					m.log.WithError(err).WithField("remote_addr", conn.RemoteAddr()).
						Warn("Failed to close problematic app conn.")
				}
			}
		}(conn, key)
	}
}

func (m *procManager) handleConn(conn net.Conn) bool {
	log := m.log.WithField("remote", conn.RemoteAddr())
	log.Debug("Accepting proc conn...")

	hello, err := appevent.DoRespHandshake(m.eb, conn)
	if err != nil {
		log.WithError(err).Error("Failed to do handshake with proc.")
		return false
	}

	log = log.WithField("hello", hello.String())
	log.Debug("Read hello from proc.")

	// Push conn to Proc.
	m.mx.RLock()
	proc, ok := m.procsByKey[hello.ProcKey]
	m.mx.RUnlock()
	if !ok {
		log.Error("Failed to find proc of given key.")
		return false
	}
	if ok := proc.InjectConn(conn); !ok {
		log.Error("Failed to associate conn with proc.")
		return false
	}
	log.Debug("Accepted proc conn.")
	return true
}

// appLogger is a logger for an app with the visor's hooks, so that the app's lines reach the
// visor's log readers too.
func (m *procManager) appLogger() *logging.MasterLogger {
	appLog := logging.NewMasterLogger()
	for _, hook := range m.mLog.HookList() {
		appLog.AddHook(hook)
	}
	return appLog
}

// Start starts the application according to its config and additional args.
func (m *procManager) Start(conf appcommon.ProcConfig) (appcommon.ProcID, error) {
	m.mx.Lock()
	defer m.mx.Unlock()

	log := m.mLog.PackageLogger("proc:" + conf.AppName + ":" + conf.ProcKey.String())

	// isDone should be called within the protection of a mutex.
	// Otherwise we may be able to start an app after calling Close.
	if isDone(m.done) {
		return 0, ErrClosed
	}

	if _, ok := m.procs[conf.AppName]; ok {
		return 0, ErrAppAlreadyStarted
	}

	// Ensure proc key is unique (just in case - this is probably not necessary).
	for {
		if _, ok := m.procsByKey[conf.ProcKey]; ok {
			conf.EnsureKey()
			continue
		}
		break
	}

	disc, ok := m.discF.AppUpdater(conf)
	if !ok {
		log.WithField("appName", conf.AppName).
			Debug("No app discovery associated with app.")
	}

	proc := NewProc(m.appLogger(), conf, disc, m, conf.AppName, m.logStorePath)
	proc.notifyHub = m.notifyHub
	m.procs[conf.AppName] = proc
	m.procsByKey[conf.ProcKey] = proc
	m.settings.opsClear(conf.AppName)

	// Clear any previous error for this app before starting
	delete(m.errors, conf.AppName)

	if err := proc.Start(); err != nil {
		delete(m.procs, conf.AppName)
		delete(m.procsByKey, conf.ProcKey)

		return 0, err
	}

	// 0 for in-process apps (and on TinyGo); the external PID otherwise.
	return appcommon.ProcID(proc.pid()), nil //nolint: gosec
}

// Register registers a proc for an external app.
func (m *procManager) Register(conf appcommon.ProcConfig) (appcommon.ProcKey, error) {
	m.mx.Lock()
	defer m.mx.Unlock()

	log := m.mLog.PackageLogger("proc:" + conf.AppName + ":" + conf.ProcKey.String())

	// isDone should be called within the protection of a mutex.
	// Otherwise we may be able to start an app after calling Close.
	if isDone(m.done) {
		return appcommon.ProcKey{}, ErrClosed
	}

	if existingProc, ok := m.procs[conf.AppName]; ok {
		if existingProc.Running() || existingProc.connected() {
			return appcommon.ProcKey{}, ErrAppAlreadyStarted
		}
		log.WithField("app", conf.AppName).Warn("Replacing a registered app that never connected")
		m.procRemove(existingProc)
		go existingProc.Stop() //nolint:errcheck // it takes the lock held here
	}

	// Ensure proc key is unique (just in case - this is probably not necessary).
	for {
		if _, ok := m.procsByKey[conf.ProcKey]; ok {
			conf.EnsureKey()
			continue
		}
		break
	}

	disc, ok := m.discF.AppUpdater(conf)
	if !ok {
		log.WithField("appName", conf.AppName).
			Debug("No app discovery associated with app.")
	}

	proc := NewProc(m.appLogger(), conf, disc, m, conf.AppName, m.logStorePath)
	proc.notifyHub = m.notifyHub
	m.procs[conf.AppName] = proc
	m.procsByKey[conf.ProcKey] = proc

	// Clear any previous error for this app
	delete(m.errors, conf.AppName)

	proc.registered = true
	go proc.serveRegistered()
	return proc.conf.ProcKey, nil
}

// Deregister de registers a proc used by an external app.
func (m *procManager) Deregister(key appcommon.ProcKey) error {
	m.mx.Lock()
	proc := m.procsByKey[key]
	m.mx.Unlock()

	// A duplicate or stale Deregister (e.g. a double DeregisterApp during
	// churn) yields a nil proc; dereferencing proc.appName would nil-panic
	// and crash the whole visor. Return ErrNoSuchApp instead.
	if proc == nil {
		return ErrNoSuchApp
	}

	m.mx.Lock()
	m.procRemove(proc)
	m.mx.Unlock()
	proc.stopRequested.Store(true)
	return proc.Stop()
}

// SetProxyStatusFn wires the visor's status-snapshot builder. See the
// ProcManager interface doc.
func (m *procManager) SetProxyStatusFn(fn func(appName string) (proxystatus.Snapshot, bool)) {
	m.mx.Lock()
	defer m.mx.Unlock()
	m.proxyStatusFn = fn
}

// ProxyStatus returns the visor-built status snapshot for appName. ok is false
// when no builder is wired or it has no data for the app.
func (m *procManager) ProxyStatus(appName string) (proxystatus.Snapshot, bool) {
	m.mx.RLock()
	fn := m.proxyStatusFn
	m.mx.RUnlock()
	if fn == nil {
		return proxystatus.Snapshot{}, false
	}
	return fn(appName)
}

// SetContactNamesFn wires the contact book view. See the ProcManager
// interface doc.
func (m *procManager) SetContactNamesFn(fn func(appName string) map[string]string) {
	m.mx.Lock()
	defer m.mx.Unlock()
	m.contactNamesFn = fn
}

// SetContactResolverNamesFn wires the resolver names view. See the ProcManager
// interface doc.
func (m *procManager) SetContactResolverNamesFn(fn func(appName string) map[string]contacts.NamedVisor) {
	m.mx.Lock()
	defer m.mx.Unlock()
	m.contactResolverNamesFn = fn
}

// ContactResolverNames returns the resolver names appName may see, or nil when
// no view is wired.
func (m *procManager) ContactResolverNames(appName string) map[string]contacts.NamedVisor {
	m.mx.RLock()
	fn := m.contactResolverNamesFn
	m.mx.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(appName)
}

// ContactNames returns the contact book names appName may see, or nil when no
// view is wired.
func (m *procManager) ContactNames(appName string) map[string]string {
	m.mx.RLock()
	fn := m.contactNamesFn
	m.mx.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(appName)
}

func (m *procManager) ProcByName(appName string) (*Proc, bool) {
	m.mx.RLock()
	defer m.mx.RUnlock()

	proc, ok := m.procs[appName]
	return proc, ok
}

func (m *procManager) ErrorByName(appName string) (string, bool) {
	m.mx.RLock()
	defer m.mx.RUnlock()

	err, ok := m.errors[appName]
	return err, ok
}

// Stop stops the application.
func (m *procManager) Stop(name string) error {
	p, err := m.pop(name)
	if err != nil {
		return err
	}
	// The live tuning knobs deliberately SURVIVE the stop. They used to be
	// cleared here, which made every `proxy stop` (and every app restart the
	// launcher does on its own) a silent reset: a sweep the operator set was
	// gone the moment the app bounced, and the bench grew a post-warm hook
	// whose whole job was re-applying it. A knob is set on the app, not on one
	// run of its process — `proxy settings --reset` forgets one.

	p.stopRequested.Store(true)
	return p.Stop()
}

// Wait waits for the application to exit.
func (m *procManager) Wait(name string) error {
	p, err := m.get(name)
	if err != nil {
		return err
	}

	// While waiting for p.Wait() call, we need app to present in the processes list,
	// so we cannot pop it before p.Wait().
	if err := p.Wait(); err != nil {
		if !isExitError(err) {
			err = fmt.Errorf("failed to run app executable %s: %w", name, err)
		}

		if err := m.popProc(name, p); err != nil {
			m.log.Debugf("Remove app <%v>: %v", name, err)
		}

		return err
	}

	err = m.popProc(name, p)

	return err
}

// Range allows to iterate over running skywire apps. Calls `next` on
// each iteration. If `next` returns falls - stops iteration.
func (m *procManager) Range(next func(name string, proc *Proc) bool) {
	m.mx.RLock()
	defer m.mx.RUnlock()

	for name, proc := range m.procs {
		if !next(name, proc) {
			break
		}
	}
}

func (m *procManager) Stats(appName string) (AppStats, error) {
	p, err := m.get(appName)
	if err != nil {
		return AppStats{}, err
	}

	stats := AppStats{
		Connections: p.ConnectionsSummary(),
	}

	startTime, ok := p.StartTime()
	if ok {
		stats.StartTime = &startTime
	}

	return stats, nil
}

// SetDetailedStatus sets detailed `status` for app `appName`.
func (m *procManager) SetDetailedStatus(appName, status string) error {
	p, err := m.get(appName)
	if err != nil {
		return err
	}

	p.SetDetailedStatus(status)

	return nil
}

// DetailedStatus gets detailed status of the app `appName`.
func (m *procManager) DetailedStatus(appName string) (string, error) {
	p, err := m.get(appName)
	if err != nil {
		return "", err
	}

	return p.DetailedStatus(), nil
}

// SetError sets error `appErr` for app `appName`.
func (m *procManager) SetError(appName, appErr string) error {
	m.mx.Lock()
	defer m.mx.Unlock()

	m.errors[appName] = appErr

	return nil
}

// GetAppPort gets port of the app `appName`.
func (m *procManager) GetAppPort(appName string) (routing.Port, error) {
	p, err := m.get(appName)
	if err != nil {
		return routing.Port(0), err
	}

	return p.GetAppPort(), nil
}

// AppByPort returns the app name registered for routing.Port p, if any.
// Linear scan over the proc map: small N (typically <10) and only
// called on rg setup, so a reverse index isn't worth the extra
// invariants.
func (m *procManager) AppByPort(p routing.Port) (string, bool) {
	m.mx.RLock()
	defer m.mx.RUnlock()
	for name, proc := range m.procs {
		if proc != nil && proc.GetAppPort() == p {
			return name, true
		}
	}
	return "", false
}

// ConnectionsSummary gets connections info for the app `appName`.
func (m *procManager) ConnectionsSummary(appName string) ([]ConnectionSummary, error) {
	p, err := m.get(appName)
	if err != nil {
		return nil, err
	}

	return p.ConnectionsSummary(), nil
}

// stopAll stops the given apps at the same time, so one slow app does not add its wait to
// that of the others.
func (m *procManager) stopAll(procs map[string]*Proc) {
	var wg sync.WaitGroup
	for name, proc := range procs {
		wg.Go(func() {
			log := m.log.WithField("app_name", name)
			proc.stopRequested.Store(true)
			if err := proc.Stop(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				log.WithError(err).Error("App stopped with unexpected error.")
				return
			}
			log.Debug("App stopped successfully.")
		})
	}
	wg.Wait()
}

// Addr returns the underlying listener's listening address (nil on TinyGo,
// where there is no TCP ingress listener — in-process apps use net.Pipe).
func (m *procManager) Addr() net.Addr {
	if m.lis == nil {
		return nil
	}
	return m.lis.Addr()
}

// Close implements io.Closer
func (m *procManager) Close() error {
	m.mx.Lock()
	if isDone(m.done) {
		m.mx.Unlock()
		return ErrClosed
	}
	close(m.done)
	procs := m.procs
	m.procs = make(map[string]*Proc)
	m.procsByKey = make(map[appcommon.ProcKey]*Proc)
	// An app that ends or connects now needs the lock.
	m.mx.Unlock()

	m.stopAll(procs)
	var err error
	if m.lis != nil {
		err = m.lis.Close()
	}
	m.connsWG.Wait()
	return err
}

// procRemove takes p out of the manager. It reports false when a later run holds its name.
// Call it with the lock held.
func (m *procManager) procRemove(p *Proc) bool {
	if m.procsByKey[p.conf.ProcKey] == p {
		delete(m.procsByKey, p.conf.ProcKey)
	}
	if m.procs[p.appName] != p {
		return false
	}
	delete(m.procs, p.appName)
	return true
}

// pop removes application from the manager instance and returns it.
func (m *procManager) pop(name string) (*Proc, error) {
	m.mx.Lock()
	defer m.mx.Unlock()

	p, ok := m.procs[name]
	if !ok {
		return nil, ErrNoSuchApp
	}

	delete(m.procs, name)
	m.procRemove(p)

	return p, nil
}

// procEnded records the error of p and stops it, unless a later run of the app
// holds its name by now. The end of an old run must not reach the new one.
func (m *procManager) procEnded(p *Proc) {
	m.mx.Lock()
	_, running := m.procs[p.appName]
	removed := m.procRemove(p)
	if removed || !running {
		m.errors[p.appName] = p.Error()
	}
	m.mx.Unlock()
	if removed {
		_ = p.Stop() //nolint:errcheck
	}
}

// popProc removes the app name while p is its current run, not when a later run
// holds it.
func (m *procManager) popProc(name string, p *Proc) error {
	m.mx.Lock()
	defer m.mx.Unlock()
	if m.procs[name] != p {
		return ErrNoSuchApp
	}
	delete(m.procs, name)
	m.procRemove(p)
	return nil
}

// get returns application from the manager instance.
func (m *procManager) get(name string) (*Proc, error) {
	m.mx.Lock()
	defer m.mx.Unlock()

	p, ok := m.procs[name]
	if !ok {
		return nil, ErrNoSuchApp
	}

	return p, nil
}

func isDone(done chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
