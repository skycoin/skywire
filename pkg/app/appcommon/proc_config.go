// Package appcommon pkg/app/appcommon/proc_config.go c2-vis-appsvc
package appcommon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

const (
	// EnvProcConfig is the env name which contains a JSON-encoded proc config.
	EnvProcConfig = "PROC_CONFIG"
)

var (
	// ErrProcConfigEnvNotDefined occurs when an expected env is not defined.
	ErrProcConfigEnvNotDefined = fmt.Errorf("env '%s' is not defined", EnvProcConfig)
)

// AppFunc is a function that runs an app in-process.
//
// Contract:
//   - Run until the supplied context is canceled, then return.
//   - On clean shutdown, return nil. On unrecoverable error, return a
//     non-nil error and log via the per-app logger obtained through
//     app.NewClient().
//   - args mirrors os.Args[1:] for the equivalent external binary, so
//     internal and external invocations of the same logical app share
//     CLI semantics.
//   - The app is responsible for creating its own app.Client via
//     app.NewClient(); the visor-side conn is wired in by ProcManager
//     before the function is called.
type AppFunc func(ctx context.Context, args []string) error

// RunMode declares whether a Proc runs as a separate OS process
// (External) or as a goroutine inside the visor (Internal). It is
// the explicit form of what was previously implied by RunFunc != nil.
type RunMode string

const (
	// RunModeUnspecified means the dispatch path will be derived from
	// the presence of ProcConfig.RunFunc. Kept for backward
	// compatibility with code paths that build ProcConfig directly.
	RunModeUnspecified RunMode = ""
	// RunModeExternal launches the proc as a separate OS process via
	// ProcConfig.BinaryLoc. POSIX credentials (ProcUser/ProcGroup) and
	// stderr capture are honored.
	RunModeExternal RunMode = "external"
	// RunModeInternal runs the proc in-process by invoking the AppFunc
	// stored in ProcConfig.RunFunc. POSIX credential drops are ignored
	// since setuid is process-wide.
	RunModeInternal RunMode = "internal"
)

// RestartPolicy declares how the supervisor should react when a Proc
// exits. Currently only Never is enforced — OnFailure and Always are
// declared up-front so the contract is stable while supervision is
// wired in a later phase.
type RestartPolicy string

const (
	// RestartNever leaves the proc stopped when it exits. Operators
	// must call StartApp again. This matches today's behavior across
	// all apps.
	RestartNever RestartPolicy = ""
	// RestartOnFailure relaunches the proc only when it returned a
	// non-nil error (or exited non-zero for external procs).
	RestartOnFailure RestartPolicy = "on-failure"
	// RestartAlways relaunches the proc on any exit, including clean.
	RestartAlways RestartPolicy = "always"
)

// ProcKey is a unique key to authenticate a proc within the app server.
type ProcKey [16]byte

// RandProcKey generates new proc key.
func RandProcKey() ProcKey {
	return ProcKey(uuid.New())
}

// String implements io.Stringer
func (k ProcKey) String() string {
	return hex.EncodeToString(k[:])
}

// Null returns true if ProcKey is null.
func (k ProcKey) Null() bool {
	return k == (ProcKey{})
}

// MarshalText implements encoding.TextMarshaller
func (k ProcKey) MarshalText() ([]byte, error) {
	return []byte(k.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaller
func (k *ProcKey) UnmarshalText(data []byte) error {
	if len(data) == 0 {
		*k = ProcKey{}
		return nil
	}
	n, err := hex.Decode(k[:], data)
	if err != nil {
		return err
	}
	if n != len(k) {
		return errors.New("invalid proc key length")
	}
	return nil
}

// ProcID identifies the current instance of an app (an app process).
// The visor is responsible for starting apps, and the started process should be provided with a ProcID.
type ProcID int

// ProcConfig defines configuration parameters for `Proc`.
type ProcConfig struct {
	AppName      string        `json:"app_name"`
	AppSrvAddr   string        `json:"app_server_addr"`
	ProcKey      ProcKey       `json:"proc_key"`
	ProcArgs     []string      `json:"proc_args"`
	ProcEnvs     []string      `json:"proc_envs"` // Additional env variables. Will be overwritten if they conflict with skywire-app specific envs.
	ProcWorkDir  string        `json:"proc_work_dir"`
	VisorPK      cipher.PubKey `json:"visor_pk"`
	RoutingPort  routing.Port  `json:"routing_port"`
	BinaryLoc    string        `json:"binary_loc"`
	LogDBLoc     string        `json:"log_db_loc"`
	LogStorePath string        `json:"log_store_path"`
	// ProcUser / ProcGroup drop the spawned process to a different
	// UID/GID before exec (POSIX, external launcher only). Ignored
	// silently when RunFunc != nil (internal launcher) since
	// credentials are process-wide.
	ProcUser  string  `json:"proc_user,omitempty"`
	ProcGroup string  `json:"proc_group,omitempty"`
	RunFunc   AppFunc `json:"-"`
	// RunMode is the explicit dispatch hint. When unset, EffectiveRunMode
	// derives the mode from RunFunc presence — preserving legacy callers
	// that construct ProcConfig directly without setting RunMode.
	RunMode RunMode `json:"run_mode,omitempty"`
	// Restart declares the supervisor's reaction when the proc exits.
	// Declared now for contract stability; enforcement lands with the
	// supervisor pass (#2775 phase 4).
	Restart RestartPolicy `json:"restart,omitempty"`
}

// EffectiveRunMode returns the RunMode the proc manager should
// dispatch on. When RunMode is explicitly set, it wins. Otherwise we
// fall back to the legacy heuristic — RunFunc != nil → Internal — so
// existing callers continue to work unchanged.
func (c *ProcConfig) EffectiveRunMode() RunMode {
	if c.RunMode != RunModeUnspecified {
		return c.RunMode
	}
	if c.RunFunc != nil {
		return RunModeInternal
	}
	return RunModeExternal
}

// ProcConfigFromEnv obtains a ProcConfig from the associated env variable, returning an error if any.
// For internal apps, this also signals that the config has been read, allowing the next app to start.
func ProcConfigFromEnv() (ProcConfig, error) {
	v, ok := os.LookupEnv(EnvProcConfig)
	if !ok {
		return ProcConfig{}, ErrProcConfigEnvNotDefined
	}
	var conf ProcConfig
	if err := json.Unmarshal([]byte(v), &conf); err != nil {
		return ProcConfig{}, fmt.Errorf("invalid %s env value: %w", EnvProcConfig, err)
	}
	// Signal that config has been read (for internal apps synchronization)
	signalConfigRead(conf.ProcKey)
	return conf, nil
}

// EnsureKey ensures that a proc key is provided in the ProcConfig.
func (c *ProcConfig) EnsureKey() {
	if c.ProcKey.Null() {
		c.ProcKey = RandProcKey()
	}
}

// Envs returns the env variables that are passed to the associated proc.
//
// PROC_CONFIG leaves ProcEnvs out, since each is a var already: one var over
// 128 KiB (MAX_ARG_STRLEN, execve(2)) made every exec fail with E2BIG.
func (c *ProcConfig) Envs() []string {
	const format = "%s=%s"
	conf := *c
	conf.ProcEnvs = nil
	return append(slices.Clone(c.ProcEnvs), fmt.Sprintf(format, EnvProcConfig, string(conf.encodeJSON())))
}

// ContainsFlag checks if a given flag has been passed to the ProcConfig.
func (c *ProcConfig) ContainsFlag(flag string) bool {
	for _, arg := range c.ProcArgs {
		if argEqualsFlag(arg, flag) {
			return true
		}
	}
	return false
}

// ArgVal returns the value associated in ProcConfig with a given flag.
func (c *ProcConfig) ArgVal(flag string) string {
	for idx, arg := range c.ProcArgs {
		if !argEqualsFlag(arg, flag) {
			continue
		}
		if _, value, ok := strings.Cut(arg, "="); ok {
			return value
		}
		if idx+1 < len(c.ProcArgs) {
			return c.ProcArgs[idx+1]
		}
	}

	return ""
}

func argEqualsFlag(arg, flag string) bool {
	arg = strings.TrimSpace(arg)

	// strip prefixed '-'s.
	for {
		if len(arg) < 1 {
			return false
		}
		if arg[0] == '-' {
			arg = arg[1:]
			continue
		}
		break
	}

	// strip anything after (inclusive) of '='.
	arg = strings.Split(arg, "=")[0]

	return arg == flag
}

func (c *ProcConfig) encodeJSON() []byte {
	b, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	return b
}

var (
	inProcessConnsMu sync.RWMutex
	inProcessConns   = make(map[ProcKey]net.Conn)

	inProcessLogsMu sync.RWMutex
	inProcessLogs   = make(map[ProcKey]logging.FieldLogger)

	// internalAppStartMu serializes internal app startup to prevent env var races
	internalAppStartMu sync.Mutex
	// configReadDones tracks channels for signaling when config has been read
	configReadDones   = make(map[ProcKey]chan struct{})
	configReadDonesMu sync.Mutex
	// internalAppEnvOwners maps an env var to the internal app that last set it.
	internalAppEnvOwners   = make(map[string]ProcKey)
	internalAppEnvOwnersMu sync.Mutex
)

// RegisterInProcessConn registers a net.Conn for an in-process app by its ProcKey.
func RegisterInProcessConn(key ProcKey, conn net.Conn) {
	inProcessConnsMu.Lock()
	defer inProcessConnsMu.Unlock()
	inProcessConns[key] = conn
}

// GetInProcessConn retrieves the net.Conn for an in-process app by its ProcKey.
func GetInProcessConn(key ProcKey) net.Conn {
	inProcessConnsMu.RLock()
	defer inProcessConnsMu.RUnlock()
	return inProcessConns[key]
}

// UnregisterInProcessConn removes the net.Conn for an in-process app by its ProcKey.
func UnregisterInProcessConn(key ProcKey) {
	inProcessConnsMu.Lock()
	defer inProcessConnsMu.Unlock()
	delete(inProcessConns, key)
}

// RegisterInProcessLogger registers the visor-side per-app logger of an
// in-process app by its ProcKey, exactly as RegisterInProcessConn registers its
// conn.
//
// An EXTERNAL app's stderr is read by the proc manager and re-logged through
// that same logger (appserver.attachCmdLogs → printStdErr), so its lines reach
// the app's bbolt log store and local/log/skywire.log. An in-process app has no
// stderr pipe: its app.Client built a private logrus straight onto the visor's
// os.Stderr, so everything it logged — including the warning naming why an
// upload failed — existed only in the visor's console. This registry is how
// app.NewClient finds the collected logger instead.
func RegisterInProcessLogger(key ProcKey, log logging.FieldLogger) {
	inProcessLogsMu.Lock()
	defer inProcessLogsMu.Unlock()
	inProcessLogs[key] = log
}

// GetInProcessLogger retrieves the logger for an in-process app by its ProcKey,
// or nil when the app is not in-process (the external case, where stderr is the
// channel).
func GetInProcessLogger(key ProcKey) logging.FieldLogger {
	inProcessLogsMu.RLock()
	defer inProcessLogsMu.RUnlock()
	return inProcessLogs[key]
}

// UnregisterInProcessLogger removes the logger for an in-process app.
func UnregisterInProcessLogger(key ProcKey) {
	inProcessLogsMu.Lock()
	defer inProcessLogsMu.Unlock()
	delete(inProcessLogs, key)
}

// AcquireInternalAppStart acquires the lock for starting an internal app.
// This must be called before setting env vars for internal apps.
// Returns a channel that should be waited on after starting the app goroutine.
func AcquireInternalAppStart(key ProcKey) chan struct{} {
	internalAppStartMu.Lock()

	configReadDonesMu.Lock()
	done := make(chan struct{})
	configReadDones[key] = done
	configReadDonesMu.Unlock()

	return done
}

// ReleaseInternalAppStart releases the lock after the app has read its config.
// The done channel should be waited on before calling this.
func ReleaseInternalAppStart(key ProcKey) {
	configReadDonesMu.Lock()
	delete(configReadDones, key)
	configReadDonesMu.Unlock()

	internalAppStartMu.Unlock()
}

// signalConfigRead signals that the config for the given ProcKey has been read.
// Called internally by ProcConfigFromEnv.
func signalConfigRead(key ProcKey) {
	configReadDonesMu.Lock()
	defer configReadDonesMu.Unlock()
	if ch, ok := configReadDones[key]; ok {
		select {
		case <-ch: // Already closed
		default:
			close(ch)
		}
	}
}

// SetInternalAppEnv sets a starting internal app's env vars and records it as
// their owner. Call it while holding the start lock.
func SetInternalAppEnv(key ProcKey, envs []string) {
	internalAppEnvOwnersMu.Lock()
	defer internalAppEnvOwnersMu.Unlock()
	for _, env := range envs {
		k, v, ok := strings.Cut(env, "=")
		if !ok {
			continue
		}
		// A var the process had before any app, like HOME, stays as it is. Not so
		// PROC_CONFIG: an inherited one belongs to the visor that started this one.
		if _, owned := internalAppEnvOwners[k]; !owned && k != EnvProcConfig {
			if _, set := os.LookupEnv(k); set {
				continue
			}
		}
		_ = os.Setenv(k, v) //nolint:errcheck
		internalAppEnvOwners[k] = key
	}
}

// EnvironWithoutInternalApps is the environment for a program that outlives the
// visor: without the vars that were set for its internal apps.
func EnvironWithoutInternalApps() []string {
	internalAppEnvOwnersMu.Lock()
	defer internalAppEnvOwnersMu.Unlock()
	return slices.DeleteFunc(os.Environ(), func(env string) bool {
		k, _, _ := strings.Cut(env, "=")
		_, owned := internalAppEnvOwners[k]
		return owned || k == EnvProcConfig
	})
}

// UnsetInternalAppEnv removes an exiting internal app's env vars under the
// start lock. Unlocked, a restart's new instance could lose its PROC_CONFIG
// between being given it and reading it, and NewClient then exits the visor.
// A var a newer instance has set since is its own and is left alone.
func UnsetInternalAppEnv(key ProcKey, envs []string) {
	internalAppStartMu.Lock()
	defer internalAppStartMu.Unlock()
	internalAppEnvOwnersMu.Lock()
	defer internalAppEnvOwnersMu.Unlock()
	for _, env := range envs {
		if k, _, ok := strings.Cut(env, "="); ok && internalAppEnvOwners[k] == key {
			_ = os.Unsetenv(k) //nolint:errcheck
			delete(internalAppEnvOwners, k)
		}
	}
}
