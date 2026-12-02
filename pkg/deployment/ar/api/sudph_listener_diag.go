// Package api pkg/deployment/ar/api/sudph_listener_diag.go c3-net-discovery
package api

import (
	"reflect"
	"unsafe"

	kcp "github.com/xtaci/kcp-go/v5"
)

// listenerSessions reports how many sessions the KCP listener's own session
// manager holds and their addresses. The manager is unexported, so this calls
// its Range method by reflection; it is diagnostic only.
func listenerSessions(l *kcp.Listener) (n int, ptrs map[uintptr]bool, ok bool) {
	if l == nil {
		return 0, nil, false
	}
	f := reflect.ValueOf(l).Elem().FieldByName("sessions")
	if !f.IsValid() || !f.CanAddr() {
		return 0, nil, false
	}
	// NewAt drops the read only flag reflect puts on unexported fields.
	m := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())) //nolint:gosec
	rangeFn := m.MethodByName("Range")
	visit := func(s *kcp.UDPSession) {
		ptrs[uintptr(unsafe.Pointer(s))] = true //nolint:gosec
	}
	if !rangeFn.IsValid() || rangeFn.Type().NumIn() != 1 || rangeFn.Type().In(0) != reflect.TypeOf(visit) {
		return 0, nil, false
	}
	ptrs = make(map[uintptr]bool)
	rangeFn.Call([]reflect.Value{reflect.ValueOf(visit)})
	return len(ptrs), ptrs, true
}
