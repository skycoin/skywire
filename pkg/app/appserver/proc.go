// Package appserver pkg/app/appserver/proc.go c2-vis-appsvc
package appserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appdisc"
	"github.com/skycoin/skywire/pkg/app/appevent"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

var (
	errProcAlreadyRunning = errors.New("process already running")
	errProcNotStarted     = errors.New("process is not started")
)

// Proc is an instance of a skywire app. It encapsulates the running process itself and the RPC server for app/visor
// communication.
type Proc struct {
	// ipcServer is the Windows IPC server (*ipc.Server on native builds). Typed
	// `any` so golang-ipc stays out of the TinyGo graph; see proc_external_*.go.
	ipcServer   any
	ipcServerWg sync.WaitGroup
	disc        appdisc.Updater // app discovery client
	conf        appcommon.ProcConfig
	log         *logging.Logger

	logDB     appcommon.LogStore
	masterLog *logging.MasterLogger // master logger for in-process apps

	// cmd is the external app's OS process (*exec.Cmd on native builds). Typed
	// `any` so os/exec stays out of the TinyGo graph; nil for in-process apps.
	cmd       any
	isRunning atomic.Int32
	waitMx    sync.Mutex
	waitErr   error

	appCtx       context.Context
	appCancelCtx context.CancelFunc

	rpcGWMu  sync.Mutex
	rpcGW    *RPCIngressGateway
	conn     net.Conn
	connCh   chan struct{}
	connOnce sync.Once
	// served is closed when the app's connection has ended.
	served chan struct{}

	// registered marks an app that somebody else started. released is closed once its
	// connections and listeners are closed.
	registered bool
	released   chan struct{}

	// stopRequested is set when the app was told to stop, so its end is no crash.
	stopRequested atomic.Bool
	stopGrace     time.Duration // externalStopGrace, shorter in tests

	discMx      sync.Mutex
	discStopped bool

	ipcServerOnce sync.Once

	m       ProcManager
	appName string

	// notifyHub routes notifications this app publishes (see Notify). Set by
	// procManager at construction; nil on a bare &Proc{} and wherever the
	// visor was built without a hub, in which case notifications drop.
	notifyHub NotificationHub

	startTimeMx sync.RWMutex
	startTime   time.Time

	statusMx sync.RWMutex
	status   string

	otpMx sync.RWMutex
	otp   string

	connDuration   int64
	connDurationMu sync.RWMutex

	errMx sync.RWMutex
	err   string

	portMx sync.RWMutex
	port   routing.Port

	cmdStderr io.ReadCloser

	readyCh   chan struct{}
	readyOnce sync.Once
}

// NewProc constructs `Proc`.
func NewProc(mLog *logging.MasterLogger, conf appcommon.ProcConfig, disc appdisc.Updater, m ProcManager,
	appName, logStorePath string) *Proc {
	if mLog == nil {
		mLog = logging.NewMasterLogger()
	}
	moduleName := fmt.Sprintf("proc:%s:%s", conf.AppName, conf.ProcKey)

	// cmd is non-nil only for external-mode apps on native builds; the os/exec
	// machinery lives in proc_external_native.go (build-tagged out of TinyGo).
	cmd := newExternalCmd(conf, mLog, moduleName)
	var stderr io.ReadCloser

	if conf.EffectiveRunMode() != appcommon.RunModeExternal && (conf.ProcUser != "" || conf.ProcGroup != "") {
		// In-process apps can't drop privileges per-goroutine — the
		// runtime moves them between OS threads, and setuid is
		// process-wide anyway. Surface the misconfiguration so the
		// operator knows the User/Group they set is being ignored.
		mLog.PackageLogger(moduleName).
			Warnf("AppConfig.User/Group ignored for in-process app %q; switch to external launcher mode if you need the privilege drop",
				conf.AppName)
	}

	var appLogDB appcommon.LogStore
	var appLog *logging.MasterLogger
	procLogger := mLog
	if conf.LogDBLoc != "" {
		appLog, appLogDB = appcommon.NewProcLogger(conf, mLog)
		procLogger = appLog
		if logStorePath != "" {
			storeLog(appLog, logStorePath)
		}

		stderr = attachCmdLogs(cmd, appLog, moduleName)
	}

	p := &Proc{
		disc:      disc,
		conf:      conf,
		log:       procLogger.PackageLogger(moduleName),
		logDB:     appLogDB,
		masterLog: appLog,
		cmd:       cmd,
		connCh:    make(chan struct{}, 1),
		m:         m,
		appName:   appName,
		readyCh:   make(chan struct{}, 1),
		served:    make(chan struct{}),
		released:  make(chan struct{}),
		stopGrace: externalStopGrace,
		cmdStderr: stderr,
	}

	if runtime.GOOS == "windows" {
		p.ipcServerWg.Add(1)
	}
	return p
}

// Logs obtains the log store.
func (p *Proc) Logs() appcommon.LogStore {
	return p.logDB
}

// StartTime returns app start time.
func (p *Proc) StartTime() (time.Time, bool) {
	if !p.Running() {
		return time.Time{}, false
	}

	p.startTimeMx.RLock()
	defer p.startTimeMx.RUnlock()

	return p.startTime, true
}

// InjectConn introduces the connection to the Proc after it is started.
// Only the first call will return true.
// It also prepares the RPC gateway.
func (p *Proc) InjectConn(conn net.Conn) bool {
	ok := false

	p.connOnce.Do(func() {
		ok = true
		p.conn = conn
		p.rpcGWMu.Lock()
		p.rpcGW = NewRPCGateway(p.log, p)
		p.rpcGWMu.Unlock()

		// Send ready signal.
		p.connCh <- struct{}{}
		close(p.connCh)
	})

	return ok
}

// AwaitConn waits for the connection. It reports false when the wait ended without one.
func (p *Proc) AwaitConn() bool {
	<-p.connCh
	if p.conn == nil {
		return false
	}
	rpcS := rpc.NewServer()
	if err := registerIngressRPC(rpcS, p.conf.ProcKey.String(), p.rpcGW); err != nil {
		panic(err)
	}

	go rpcS.ServeConn(&endNotifyConn{Conn: p.conn, ended: p.served})

	p.log.Debug("Associated and serving proc conn.")
	return true
}

// endNotifyConn closes ended at its first read error. ServeConn itself only returns after all
// pending calls, and a waiting Accept has no end until the listeners are closed.
type endNotifyConn struct {
	net.Conn
	ended chan struct{}
	once  sync.Once
}

func (c *endNotifyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		c.once.Do(func() { close(c.ended) })
	}
	return n, err
}

// connected reports whether the app ever connected. A registered app that disconnects is
// taken out of the manager.
func (p *Proc) connected() bool {
	p.rpcGWMu.Lock()
	defer p.rpcGWMu.Unlock()
	return p.rpcGW != nil
}

// serveRegistered serves an app that somebody else started until it disconnects or is
// stopped, then frees its ports.
func (p *Proc) serveRegistered() {
	if p.AwaitConn() {
		<-p.served
		p.connsClose()
	}
	p.discStop()
	close(p.released)
	if pm, ok := p.m.(*procManager); ok {
		pm.mx.Lock()
		pm.procRemove(p)
		pm.mx.Unlock()
	}
}

// connsClose closes the app's own connection and all it opened through the visor.
func (p *Proc) connsClose() {
	if err := p.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		p.log.WithError(err).Warn("Closing proc conn returned unexpected error.")
	}
	p.rpcGW.cm.CloseAll()
	p.rpcGW.lm.CloseAll()
}

// StopRequested reports whether the app was told to stop, by the operator or by the end of
// the visor.
func (p *Proc) StopRequested() bool { return p.stopRequested.Load() }

// discStart lists the app in service discovery, unless it was stopped already.
func (p *Proc) discStart() {
	p.discMx.Lock()
	defer p.discMx.Unlock()
	if !p.discStopped {
		p.disc.Start()
	}
}

func (p *Proc) discStop() {
	p.discMx.Lock()
	defer p.discMx.Unlock()
	p.discStopped = true
	p.disc.Stop()
}

// discStartWhenReady lists the app once it reports that it runs.
func (p *Proc) discStartWhenReady() {
	select {
	case <-p.readyCh:
		p.discStart()
	case <-p.appCtx.Done():
	}
}

// ipcServerDone ends the wait for the Windows IPC server, also when there will be none.
func (p *Proc) ipcServerDone() {
	if runtime.GOOS == "windows" {
		p.ipcServerOnce.Do(p.ipcServerWg.Done)
	}
}

// Start starts the application.
func (p *Proc) Start() error {
	if !p.isRunning.CompareAndSwap(0, 1) {
		return errProcAlreadyRunning
	}

	p.waitMx.Lock()

	p.startTimeMx.Lock()
	p.startTime = time.Now().UTC()
	p.startTimeMx.Unlock()

	switch p.conf.EffectiveRunMode() {
	case appcommon.RunModeInternal:
		return p.startInProcess()
	default:
		return p.startExternal()
	}
}

func (p *Proc) startInProcess() error {
	p.appCtx, p.appCancelCtx = context.WithCancel(context.Background()) //nolint:gosec

	runFunc := p.conf.RunFunc

	appConn, serverConn := net.Pipe()
	appcommon.RegisterInProcessConn(p.conf.ProcKey, appConn)
	// …and the logger beside it: an in-process app has no stderr pipe for
	// attachCmdLogs to read, so without this its app.Client logs onto the
	// visor's console only — never into the app's log store or
	// local/log/skywire.log, where a failure is looked for afterwards.
	appcommon.RegisterInProcessLogger(p.conf.ProcKey, p.log)

	// Acquire lock to serialize env var access for internal apps
	// This prevents race conditions where multiple apps overwrite each other's PROC_CONFIG
	configReadDone := appcommon.AcquireInternalAppStart(p.conf.ProcKey)

	envs := p.conf.Envs()
	appcommon.SetInternalAppEnv(p.conf.ProcKey, envs)

	// An app that returns or is stopped before it connected would leave the handshake below
	// waiting on the pipe for good.
	context.AfterFunc(p.appCtx, func() {
		_ = serverConn.Close() //nolint:errcheck
		_ = appConn.Close()    //nolint:errcheck
	})

	runReturned := make(chan struct{})
	var runErr error // read it after runReturned is closed
	go func() {
		// Internal apps use their isolated logger directly via p.log
		// Do NOT replace global os.Stdout/os.Stderr as it causes race conditions
		// when multiple internal apps run concurrently

		defer func() {
			if r := recover(); r != nil {
				runErr = fmt.Errorf("app panic: %v", r)
				p.SetError(runErr.Error())
				p.log.Errorf("App %s panicked: %v", p.conf.AppName, r)
			}

			// The return of RunFunc is what the exit is for an external app. Cancel before the
			// env is unset, since that waits for the start lock the start may still hold.
			p.appCancelCtx()
			appcommon.UnsetInternalAppEnv(p.conf.ProcKey, envs)
			close(runReturned)
		}()

		p.log.Debug("Calling app RunFunc")
		runErr = runFunc(p.appCtx, p.conf.ProcArgs)
		if p.StopRequested() && errors.Is(runErr, context.Canceled) {
			runErr = nil
		}
		if runErr != nil {
			p.SetError(runErr.Error())
			p.log.WithError(runErr).Error("App RunFunc returned error")
		} else {
			p.log.Debug("App RunFunc returned normally")
		}
	}()

	// Wait for app to read config (with timeout to prevent deadlock)
	select {
	case <-configReadDone:
		// App has read its config, safe to release lock
	case <-p.appCtx.Done():
		// App ended without reading it
	case <-time.After(30 * time.Second):
		p.log.Warn("Timeout waiting for app to read config, releasing lock anyway")
	}
	appcommon.ReleaseInternalAppStart(p.conf.ProcKey)

	go func() {
		defer func() {
			appcommon.UnregisterInProcessConn(p.conf.ProcKey)
			appcommon.UnregisterInProcessLogger(p.conf.ProcKey)
			p.ended()
		}()

		defer p.waitMx.Unlock()
		defer func() {
			p.appCancelCtx()
			if p.runFuncAwaitReturn(runReturned) && !p.StopRequested() {
				p.waitErr = runErr
			}
		}()
		defer p.ipcServerDone()

		pm, ok := p.m.(*procManager)
		if !ok {
			p.log.Error("Failed to cast ProcManager to procManager.")
			return
		}
		hello, err := appevent.DoRespHandshake(pm.eb, serverConn)
		if err != nil {
			p.log.WithError(err).Error("Failed to do handshake with in-process app.")
			return
		}
		if hello.ProcKey != p.conf.ProcKey {
			p.log.Error("In-process app hello ProcKey mismatch.")
			return
		}
		if !p.InjectConn(serverConn) || !p.AwaitConn() {
			return
		}

		go p.discStartWhenReady()
		defer p.discStop()

		if err := p.startWindowsIPCServer(); err != nil {
			p.log.WithError(err).Error("Failed to start the IPC server.")
			return
		}

		<-p.appCtx.Done()
		p.connsClose()
	}()

	return nil
}

// ended tells the manager that this run of the app is over.
func (p *Proc) ended() {
	if pm, ok := p.m.(*procManager); ok {
		pm.procEnded(p)
		return
	}
	_ = p.m.SetError(p.appName, p.Error()) //nolint:errcheck
	_ = p.m.Stop(p.appName)                //nolint:errcheck
}

// runFuncStopGrace bounds how long Stop waits for an in-process app's RunFunc
// to return once its context is canceled. An app that ignores the context
// cannot be killed, so the wait gives up and warns.
const runFuncStopGrace = 10 * time.Second

// runFuncAwaitReturn holds Stop and Wait until RunFunc has returned, as an
// external app's process has exited by then. Returning earlier let a stopped
// app go on writing to its work dir, or a restart run beside the old one.
func (p *Proc) runFuncAwaitReturn(runReturned <-chan struct{}) bool {
	timer := time.NewTimer(runFuncStopGrace)
	defer timer.Stop()
	select {
	case <-runReturned:
		return true
	case <-timer.C:
		p.log.Warnf("App RunFunc did not return within %s of the stop", runFuncStopGrace)
		return false
	}
}

// externalStopGrace is how long an external app may take to end before it is killed. A
// coin daemon needs some seconds to close its database.
const externalStopGrace = 20 * time.Second

// Stop stops the application.
func (p *Proc) Stop() error {
	if p.registered {
		p.connOnce.Do(func() { close(p.connCh) })
		if p.conn != nil {
			_ = p.conn.Close() //nolint:errcheck
		}
		<-p.released
		return nil
	}
	if p.isRunning.Load() == 0 {
		return errProcNotStarted
	}

	if p.appCancelCtx != nil {
		p.appCancelCtx()
	}

	kill := time.AfterFunc(p.stopGrace, p.kill)
	defer kill.Stop()

	// External app: deliver the stop signal (SIGINT / IPC shutdown). No-op for
	// in-process apps and on TinyGo (see proc_external_*.go).
	if err := p.signalStop(); err != nil {
		return err
	}

	p.discStop()

	p.waitMx.Lock()
	defer func() {
		p.closeIPCServer()
		if p.cmdStderr != nil {
			_ = p.cmdStderr.Close() //nolint:errcheck
		}
		p.waitMx.Unlock()
		p.connOnce.Do(func() { close(p.connCh) })
	}()

	return nil
}

// Wait waits for the application cmd to exit.
func (p *Proc) Wait() error {
	if p.isRunning.Load() != 1 {
		return errProcNotStarted
	}

	// the lock will be acquired as soon as the cmd finishes its work
	p.waitMx.Lock()
	defer p.waitMx.Unlock()

	return p.waitErr
}

// Running checks whether application cmd is running.
func (p *Proc) Running() bool {
	return p.isRunning.Load() == 1
}

// SetDetailedStatus sets proc's detailed status.
func (p *Proc) SetDetailedStatus(status string) {
	p.statusMx.Lock()
	defer p.statusMx.Unlock()
	if status == AppDetailedStatusRunning {
		p.readyOnce.Do(func() { close(p.readyCh) })
	}

	// "Starting" is never something an app reports about itself once it is up:
	// it is the optimistic marker the hypervisor's app handler writes straight
	// after StartApp, so the UI dot turns amber for the gap between "launched"
	// and "the app said it is running".
	//
	// Against a REMOTE visor those two calls are a full RPC round-trip apart,
	// and an in-process app on the other end (skychat on a phone) reaches its
	// own "Running" inside that gap. The marker then lands last and pins the
	// app at "Starting" for the rest of the proc's life, because nothing ever
	// re-reports "Running" — the app says it exactly once, at startup.
	// Restarting the app from the same remote UI loses the same race again;
	// only restarting the visor cleared it, because autostart never goes
	// through that handler.
	//
	// So: once this proc has reported ready, a "Starting" is stale by
	// construction. Drop it. Statuses an app legitimately falls back to after
	// running — "Connecting", "Connection failed, reconnecting" — are not
	// "Starting" and are unaffected.
	if status == AppDetailedStatusStarting && p.reportedReady() {
		return
	}

	if status == AppDetailedStatusRunning || status == AppDetailedStatusStopped {
		p.log.Infof("App %v is %v", p.appName, status)
	}

	p.status = status
}

// reportedReady reports whether the app behind this proc has already announced
// itself as running — readyCh is closed by the first "Running" status and a
// restart builds a fresh Proc, so this is scoped to one app run. Nil-channel
// safe: a bare &Proc{} reads as not ready.
func (p *Proc) reportedReady() bool {
	select {
	case <-p.readyCh:
		return true
	default:
		return false
	}
}

// SetConnectionDuration sets the proc's connection duration
func (p *Proc) SetConnectionDuration(dur int64) {
	p.connDurationMu.Lock()
	defer p.connDurationMu.Unlock()
	p.connDuration = dur
}

// ConnectionDuration gets proc's connection duration
func (p *Proc) ConnectionDuration() int64 {
	p.connDurationMu.RLock()
	defer p.connDurationMu.RUnlock()
	return p.connDuration
}

// DetailedStatus gets proc's detailed status.
func (p *Proc) DetailedStatus() string {
	p.statusMx.RLock()
	defer p.statusMx.RUnlock()

	return p.status
}

// Notify forwards a notification the app published to the visor's notification
// hub, which decides which sink (if any) can actually reach the user.
//
// Best-effort and total-no-op safe: the hub is nil on a bare &Proc{} (unit
// tests) and on the browser wasm-visor, and a nil hub simply drops. The App
// field is re-stamped from this proc's own config so the hub always attributes
// the event correctly even if the caller left it empty or lied.
func (p *Proc) Notify(n NotifyReq) {
	if p.notifyHub == nil {
		return
	}
	n.App = p.conf.AppName
	p.notifyHub.Publish(n)
}

// SetOTP sets the proc's current one-time code. Apps that gate their own UI
// publish it here so an operator can read it from the (authenticated)
// hypervisor app list. Deliberately not logged — app logs are retrievable over
// the API and may be shipped off-box.
func (p *Proc) SetOTP(otp string) {
	p.otpMx.Lock()
	defer p.otpMx.Unlock()
	p.otp = otp
}

// OTP gets the proc's current one-time code.
func (p *Proc) OTP() string {
	p.otpMx.RLock()
	defer p.otpMx.RUnlock()

	return p.otp
}

// SetError sets proc's detailed status error.
func (p *Proc) SetError(appErr string) {
	p.errMx.Lock()
	defer p.errMx.Unlock()

	p.err = appErr
}

// SetAppPort sets the proc's connection port
func (p *Proc) SetAppPort(port routing.Port) {
	p.portMx.Lock()
	defer p.portMx.Unlock()
	p.port = port
}

// GetAppPort gets the proc's connection port
func (p *Proc) GetAppPort() routing.Port {
	p.portMx.Lock()
	defer p.portMx.Unlock()

	return p.port
}

// Error gets proc's error.
func (p *Proc) Error() string {
	p.errMx.RLock()
	defer p.errMx.RUnlock()

	return p.err
}

// ConnectionPeers lists the remote keys of the app's open connections by
// network, such as "skynet" and "dmsg". Nil when the app has none.
func (p *Proc) ConnectionPeers() map[string][]cipher.PubKey {
	p.rpcGWMu.Lock()
	rpcGW := p.rpcGW
	p.rpcGWMu.Unlock()
	if rpcGW == nil {
		return nil
	}
	var out map[string][]cipher.PubKey
	rpcGW.cm.DoRange(func(_ uint16, v any) bool {
		conn, ok := v.(net.Conn)
		if !ok || conn == nil {
			return true
		}
		addr, ok := conn.RemoteAddr().(appnet.Addr)
		if !ok {
			return true
		}
		if out == nil {
			out = make(map[string][]cipher.PubKey)
		}
		out[string(addr.Net)] = append(out[string(addr.Net)], addr.PubKey)
		return true
	})
	return out
}

// ConnectionSummary sums up the connection stats.
type ConnectionSummary struct {
	Alive              bool          `json:"is_alive"`
	Latency            time.Duration `json:"latency"`
	UploadSpeed        uint32        `json:"upload_speed"`
	DownloadSpeed      uint32        `json:"download_speed"`
	BandwidthSent      uint64        `json:"bandwidth_sent"`
	BandwidthReceived  uint64        `json:"bandwidth_received"`
	Error              string        `json:"error"`
	ConnectionDuration int64         `json:"connection_duration,omitempty"`
}

// ConnectionsSummary returns all of the proc's connections stats.
func (p *Proc) ConnectionsSummary() []ConnectionSummary {
	p.rpcGWMu.Lock()
	rpcGW := p.rpcGW
	p.rpcGWMu.Unlock()

	if rpcGW == nil {
		return nil
	}

	var summaries []ConnectionSummary
	rpcGW.cm.DoRange(func(_ uint16, v any) bool {
		if v == nil {
			summaries = append(summaries, ConnectionSummary{})
			return true
		}

		conn, ok := v.(net.Conn)
		if !ok {
			summaries = append(summaries, ConnectionSummary{})
		}

		wrappedConn := conn.(*appnet.WrappedConn)

		skywireConn, skywireOK := wrappedConn.Conn.(*appnet.SkywireConn)
		if !skywireOK {
			summaries = append(summaries, ConnectionSummary{
				Error: "Can't get such info from this conn",
			})
			return true
		}
		summaries = append(summaries, ConnectionSummary{
			Alive: skywireConn.Alive(),
			// Latency in summary is expected to be in ms and not ns so we change the base to ms
			Latency:            time.Duration(skywireConn.Latency().Milliseconds()),
			UploadSpeed:        skywireConn.UploadSpeed(),
			DownloadSpeed:      skywireConn.DownloadSpeed(),
			BandwidthSent:      skywireConn.BandwidthSent(),
			BandwidthReceived:  skywireConn.BandwidthReceived(),
			ConnectionDuration: p.ConnectionDuration(),
		})

		return true
	})

	return summaries
}

// logFileHooks holds the hook of each log file. Two writers on one file rotate it apart, and
// the lines of one of them are lost.
var logFileHooks sync.Map

// LogFileHook returns the one hook that writes the text log at path.
func LogFileHook(path string) logging.Hook {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	hook, _ := logFileHooks.LoadOrStore(path, newAppLogHook(path))
	return hook.(logging.Hook)
}

// storeLog attaches the app's file log hook at <local_path>/log/skywire.log, unless it came
// with the visor's hooks.
func storeLog(log *logging.MasterLogger, localPath string) {
	hook := LogFileHook(filepath.Join(localPath, "log", "skywire.log"))
	if !slices.Contains(log.HookList(), hook) {
		log.AddHook(hook)
	}
}

// newAppLogHook builds the file hook for the app log at path.
//
// One writer, deliberately. This once had a lumberjack.Logger per level, all
// over this same file. Rotation is per writer, so whichever level first
// crossed MaxSize renamed the file while the others kept writing to the
// renamed, then reaped, inode, and the INFO, WARN and ERROR lines were lost.
// One writer keeps every level on a single rotating file.
func newAppLogHook(path string) logging.Hook {
	return logging.NewFormatterHook(&lumberjack.Logger{
		Filename:   path,
		MaxSize:    1,
		MaxBackups: 1,
		MaxAge:     1,
	}, logging.TraceLevel, &logging.TextFormatter{
		DisableColors:   true,
		FullTimestamp:   true,
		ForceFormatting: true,
	})
}
