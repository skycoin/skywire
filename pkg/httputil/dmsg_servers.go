// Package httputil pkg/httputil/dmsg_servers.go c0-com-http
package httputil

import "sync/atomic"

// DmsgServerList holds the dmsg servers a service is on. One goroutine keeps it current
// while /health reads it.
type DmsgServerList struct{ list atomic.Pointer[[]string] }

// Store sets the list.
func (l *DmsgServerList) Store(servers []string) { l.list.Store(&servers) }

// Load returns the list, empty but not nil before the first Store.
func (l *DmsgServerList) Load() []string {
	if p := l.list.Load(); p != nil && *p != nil {
		return *p
	}
	return []string{}
}
