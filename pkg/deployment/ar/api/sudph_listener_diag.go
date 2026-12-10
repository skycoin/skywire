// Package api pkg/deployment/ar/api/sudph_listener_diag.go c3-net-discovery
package api

import (
	"reflect"
	"unsafe"

	kcp "github.com/0magnet/kcp-go/v5"
)

// listenerSessionSet is the part of the KCP listener's unexported session
// manager this reads. Since kcp-go v5.7 it is a concurrent map (connmgr.go).
type listenerSessionSet interface {
	Range(func(*kcp.UDPSession))
	Size() int
}

// listenerSessions reports how many sessions the KCP listener's own session
// manager holds and the addresses of those sessions. The manager is
// unexported, so this reaches it by reflection; it is diagnostic only.
func listenerSessions(l *kcp.Listener) (n int, ptrs map[uintptr]bool, ok bool) {
	if l == nil {
		return 0, nil, false
	}
	f := reflect.ValueOf(l).Elem().FieldByName("sessions")
	if !f.IsValid() || !f.CanAddr() {
		return 0, nil, false
	}
	set, ok := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Interface().(listenerSessionSet) //nolint:gosec
	if !ok {
		return 0, nil, false
	}
	ptrs = make(map[uintptr]bool, set.Size())
	set.Range(func(s *kcp.UDPSession) {
		ptrs[uintptr(unsafe.Pointer(s))] = true //nolint:gosec
	})
	return len(ptrs), ptrs, true
}
