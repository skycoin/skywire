// Package appserver pkg/app/appserver/app_settings.go c2-vis-appsvc
//
// Per-app live settings. The app pulls them with a version, as the visor cannot push.
// They survive app stops, and ops are one-time actions acked by sequence.
package appserver

import (
	"maps"
	"sync"
)

// appSettings is the visor's per-app knob store. The gateway carries values without
// parsing or validating them.
type appSettings struct {
	mx sync.RWMutex
	// values is the FULL intended set per app: a knob missing from it means
	// "compiled default", so a reset is a delete rather than a sentinel.
	values map[string]map[string]int64
	// text is the same for the list knobs.
	text map[string]map[string]string
	// version is bumped on every change, applied is the version the app last
	// told us it had installed. version != applied is the CLI's "pending".
	version map[string]uint64
	applied map[string]uint64
	// ops is the pending op queue per app, oldest first, and opSeq stamps them. An op leaves
	// once the app reports its sequence applied.
	ops   map[string][]AppOp
	opSeq map[string]uint64
}

// AppOp is a one-time instruction for a running app. Kind names it, Arg is its single
// parameter and Seq orders it and is acked.
type AppOp struct {
	Seq  uint64 `json:"seq"`
	Kind string `json:"kind"`
	Arg  int64  `json:"arg,omitempty"`
}

// AppOpCutTunnel closes the one app tunnel dialed from the local port in Arg, the
// dst_port in `proxy mux info`. The app's pool replaces it.
const AppOpCutTunnel = "cut-tunnel"

// AppOpConsumedTunnel says a tunnel was re-homed into a mux leg
// (docs/design/leg-rehome.md), so the app drops it without hurrying to replace it.
const AppOpConsumedTunnel = "consumed-tunnel"

func newAppSettings() *appSettings {
	return &appSettings{
		values:  make(map[string]map[string]int64),
		text:    make(map[string]map[string]string),
		version: make(map[string]uint64),
		applied: make(map[string]uint64),
		ops:     make(map[string][]AppOp),
		opSeq:   make(map[string]uint64),
	}
}

// pull records the applied version, drops acked ops and returns the current values and
// version. Values are nil when the app is up to date.
func (s *appSettings) pull(appName string, applied, opsApplied uint64) (map[string]int64, map[string]string, []AppOp, uint64) {
	s.mx.Lock()
	defer s.mx.Unlock()
	s.applied[appName] = applied
	if opsApplied > 0 {
		s.dropAckedOpsLocked(appName, opsApplied)
	}
	ops := s.ops[appName]
	if len(ops) > 0 {
		ops = append([]AppOp(nil), ops...)
	} else {
		ops = nil
	}
	v := s.version[appName]
	if applied == v {
		return nil, nil, ops, v
	}
	return copyValues(s.values[appName]), copyText(s.text[appName]), ops, v
}

func (s *appSettings) dropAckedOpsLocked(appName string, acked uint64) {
	pending := s.ops[appName]
	keep := pending[:0]
	for _, op := range pending {
		if op.Seq > acked {
			keep = append(keep, op)
		}
	}
	if len(keep) == 0 {
		delete(s.ops, appName)
		return
	}
	s.ops[appName] = keep
}

// set replaces the whole intended set for appName and returns the new version.
// Empty or nil maps are a full reset.
func (s *appSettings) set(appName string, vals map[string]int64, text map[string]string) uint64 {
	s.mx.Lock()
	defer s.mx.Unlock()
	if len(vals) == 0 {
		delete(s.values, appName)
	} else {
		s.values[appName] = copyValues(vals)
	}
	if len(text) == 0 {
		delete(s.text, appName)
	} else {
		s.text[appName] = copyText(text)
	}
	s.version[appName]++
	return s.version[appName]
}

// opsClear drops the pending ops of an app that starts anew. They name tunnels of its last run.
func (s *appSettings) opsClear(appName string) {
	s.mx.Lock()
	defer s.mx.Unlock()
	delete(s.ops, appName)
}

// queueOp appends one op for appName and returns its sequence.
func (s *appSettings) queueOp(appName, kind string, arg int64) uint64 {
	s.mx.Lock()
	defer s.mx.Unlock()
	s.opSeq[appName]++
	seq := s.opSeq[appName]
	s.ops[appName] = append(s.ops[appName], AppOp{Seq: seq, Kind: kind, Arg: arg})
	return seq
}

// state is the CLI's read: the intended values, the version they carry, and
// the version the app last reported applying.
func (s *appSettings) state(appName string) (map[string]int64, map[string]string, uint64, uint64) {
	s.mx.RLock()
	defer s.mx.RUnlock()
	return copyValues(s.values[appName]), copyText(s.text[appName]), s.version[appName], s.applied[appName]
}

// all is the visor's read for persistence: every app's intended set.
func (s *appSettings) all() (map[string]map[string]int64, map[string]map[string]string) {
	s.mx.RLock()
	defer s.mx.RUnlock()
	vals := make(map[string]map[string]int64, len(s.values))
	for app, v := range s.values {
		vals[app] = copyValues(v)
	}
	text := make(map[string]map[string]string, len(s.text))
	for app, t := range s.text {
		text[app] = copyText(t)
	}
	return vals, text
}

func copyValues(in map[string]int64) map[string]int64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int64, len(in))
	maps.Copy(out, in)
	return out
}

func copyText(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	maps.Copy(out, in)
	return out
}

// AppSettingsResp is what an app gets back from the AppSettings ingress call.
type AppSettingsResp struct {
	// Version is the visor's current version for this app. The app stores it
	// and reports it as Applied on the next poll.
	Version uint64 `json:"version"`
	// Values is the full intended set, or nil when there is nothing to do. A reset is an
	// empty non-nil map at a new version.
	Values map[string]int64 `json:"values,omitempty"`
	// Text is the same for the list knobs.
	Text map[string]string `json:"text,omitempty"`
	// Ops are the pending instructions, oldest first. They are sent on every poll until
	// acked, so a lost answer does not lose an op.
	Ops []AppOp `json:"ops,omitempty"`
	// Changed distinguishes the two nil cases above.
	Changed bool `json:"changed"`
}

// AppSettingsReq is an app polling for its settings, reporting the version it
// currently has installed and the highest op sequence it has applied.
type AppSettingsReq struct {
	Applied    uint64 `json:"applied"`
	OpsApplied uint64 `json:"ops_applied,omitempty"`
}

// SetAppSettings replaces the live tuning knobs held for appName and returns
// the new version. Implements ProcManager.
func (m *procManager) SetAppSettings(appName string, vals map[string]int64, text map[string]string) uint64 {
	return m.settings.set(appName, vals, text)
}

// QueueAppOp queues one edge-triggered op for appName. Implements ProcManager.
func (m *procManager) QueueAppOp(appName, kind string, arg int64) uint64 {
	return m.settings.queueOp(appName, kind, arg)
}

// AllAppSettings returns every app's intended set. Implements ProcManager.
func (m *procManager) AllAppSettings() (map[string]map[string]int64, map[string]map[string]string) {
	return m.settings.all()
}

// AppSettings answers an app's poll for its knobs. Implements ProcManager.
func (m *procManager) AppSettings(appName string, applied, opsApplied uint64) (map[string]int64, map[string]string, []AppOp, uint64) {
	return m.settings.pull(appName, applied, opsApplied)
}

// AppSettingsState reports the intended values, their version, and the version
// the app last acknowledged. Implements ProcManager.
func (m *procManager) AppSettingsState(appName string) (map[string]int64, map[string]string, uint64, uint64) {
	return m.settings.state(appName)
}
