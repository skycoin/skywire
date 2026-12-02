// Package api pkg/deployment/ar/api/sudph_listener_diag.go c3-net-discovery
package api

import (
	"reflect"
	"sync"
	"unsafe"

	kcp "github.com/xtaci/kcp-go/v5"
)

// listenerSessions reports how many sessions the KCP listener holds and their
// addresses. The fields are unexported, so this reaches them by reflection and
// returns ok=false for a layout it does not know. It is diagnostic only.
func listenerSessions(l *kcp.Listener) (n int, ptrs map[uintptr]bool, ok bool) {
	if l == nil {
		return 0, nil, false
	}
	v := reflect.ValueOf(l).Elem()
	f := v.FieldByName("sessions")
	if !f.IsValid() || !f.CanAddr() {
		return 0, nil, false
	}
	if f.Kind() == reflect.Map {
		return listenerSessionsMap(f, v.FieldByName("sessionLock"))
	}
	return listenerSessionsRange(f)
}

// listenerSessionsMap reads the map under the listener's lock, the layout
// kcp-go used up to v5.7.7.
func listenerSessionsMap(m, mu reflect.Value) (int, map[uintptr]bool, bool) {
	if !mu.IsValid() || !mu.CanAddr() || mu.Type() != reflect.TypeOf(sync.RWMutex{}) {
		return 0, nil, false
	}
	lock := (*sync.RWMutex)(unsafe.Pointer(mu.UnsafeAddr())) //nolint:gosec
	lock.RLock()
	defer lock.RUnlock()
	ptrs := make(map[uintptr]bool, m.Len())
	it := m.MapRange()
	for it.Next() {
		ptrs[it.Value().Pointer()] = true
	}
	return m.Len(), ptrs, true
}

// listenerSessionsRange calls the session manager's Range method, the layout
// kcp-go uses from v5.7.8.
func listenerSessionsRange(f reflect.Value) (int, map[uintptr]bool, bool) {
	// NewAt drops the read only flag reflect puts on unexported fields.
	m := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())) //nolint:gosec
	rangeFn := m.MethodByName("Range")
	ptrs := make(map[uintptr]bool)
	visit := func(s *kcp.UDPSession) {
		ptrs[uintptr(unsafe.Pointer(s))] = true //nolint:gosec
	}
	if !rangeFn.IsValid() || rangeFn.Type().NumIn() != 1 || rangeFn.Type().In(0) != reflect.TypeOf(visit) {
		return 0, nil, false
	}
	rangeFn.Call([]reflect.Value{reflect.ValueOf(visit)})
	return len(ptrs), ptrs, true
}
