// Package ptyfswebdav pkg/ptyfswebdav/locks.go c3-vis-pty
package ptyfswebdav

import (
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/webdav"
)

// driveLocks is a webdav.LockSystem that grants every lock and refuses no
// request. A drive has one client, which guards files between its programs.
type driveLocks struct {
	mu     sync.Mutex
	locked map[string]webdav.LockDetails // by token
}

func newDriveLocks() *driveLocks {
	return &driveLocks{locked: map[string]webdav.LockDetails{}}
}

// Confirm implements webdav.LockSystem.
func (l *driveLocks) Confirm(time.Time, string, string, ...webdav.Condition) (func(), error) {
	return func() {}, nil
}

// Create implements webdav.LockSystem.
func (l *driveLocks) Create(_ time.Time, details webdav.LockDetails) (string, error) {
	token := "opaquelocktoken:" + uuid.NewString() // RFC 4918 appendix C
	l.mu.Lock()
	defer l.mu.Unlock()
	l.locked[token] = details
	return token, nil
}

// Refresh implements webdav.LockSystem.
func (l *driveLocks) Refresh(_ time.Time, token string, duration time.Duration) (webdav.LockDetails, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	details, ok := l.locked[token]
	if !ok {
		return details, webdav.ErrNoSuchLock
	}
	details.Duration = duration
	l.locked[token] = details
	return details, nil
}

// Unlock implements webdav.LockSystem.
func (l *driveLocks) Unlock(_ time.Time, token string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.locked[token]; !ok {
		return webdav.ErrNoSuchLock
	}
	delete(l.locked, token)
	return nil
}
