//go:build !mobile

// Package visor pkg/visor/hypervisor_file_session.go c3-vis-core
package visor

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/sftp"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/skyenv"
)

const (
	// fileSessionIdle is how long a session stays open for the next click.
	fileSessionIdle = 2 * time.Minute
	// fileSessionWait is below remoteVisorTimeout, so that a dead session is
	// closed by the request that found it.
	fileSessionWait = remoteVisorTimeout - 2*time.Second
)

// fileSession is an sftp session of the Files tab with one visor.
type fileSession struct {
	*sftp.Client
	// root is true when the visor serves the files as root.
	root bool
	idle *time.Timer
}

type fileSessionKey struct {
	pk   cipher.PubKey
	user string
}

// fileSessions keeps sessions open between the requests of a page.
type fileSessions struct {
	mu   sync.Mutex
	open map[fileSessionKey]*fileSession
}

// Use runs f with the session of key, opened by dial when there is none. A
// session that takes longer than fileSessionWait is closed, which ends f.
func (s *fileSessions) Use(key fileSessionKey, dial func() (*fileSession, error), f func(*fileSession) error) error {
	s.mu.Lock()
	session := s.open[key]
	s.mu.Unlock()
	if session == nil {
		var err error
		if session, err = dial(); err != nil {
			return err
		}
		s.keep(key, session)
	}
	session.idle.Reset(fileSessionIdle)
	limit := time.AfterFunc(fileSessionWait, func() { _ = session.Close() }) //nolint:errcheck
	defer limit.Stop()
	return f(session)
}

func (s *fileSessions) keep(key fileSessionKey, session *fileSession) {
	session.idle = time.AfterFunc(fileSessionIdle, func() { _ = session.Close() }) //nolint:errcheck
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = make(map[fileSessionKey]*fileSession)
	}
	s.open[key] = session
	go func() {
		_ = session.Wait() //nolint:errcheck
		session.idle.Stop()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.open[key] == session {
			delete(s.open, key)
		}
	}()
}

// fileSessionOpen opens an sftp session with the visor of key.
func (hv *Hypervisor) fileSessionOpen(key fileSessionKey) (*fileSession, error) {
	rwc, err := hv.fileSessionDial(key)
	if err != nil {
		return nil, err
	}
	limit := time.AfterFunc(fileSessionWait, func() { _ = rwc.Close() }) //nolint:errcheck
	defer limit.Stop()
	client, err := sftp.NewClientPipe(rwc, rwc, sftp.UseConcurrentWrites(true))
	if err != nil {
		_ = rwc.Close() //nolint:errcheck
		return nil, err
	}
	session := &fileSession{Client: client}
	// The owner of /proc/self is no help: sftp on Android leaves owners out,
	// which reads as 0.
	if status, err := client.Open("/proc/self/status"); err == nil {
		session.root = processStatusRoot(status)
		_ = status.Close() //nolint:errcheck
	}
	return session, nil
}

// processStatusRoot reports whether the effective user in a /proc status file is root.
// https://man7.org/linux/man-pages/man5/proc_pid_status.5.html
func processStatusRoot(status io.Reader) bool {
	lines := bufio.NewScanner(status)
	for lines.Scan() {
		if fields := strings.Fields(lines.Text()); len(fields) > 2 && fields[0] == "Uid:" {
			return fields[2] == "0"
		}
	}
	return false
}

func (hv *Hypervisor) fileSessionDial(key fileSessionKey) (io.ReadWriteCloser, error) {
	if key.pk == hv.c.PK {
		if hv.visor == nil || hv.visor.dmsgPty == nil {
			return nil, errUI2FilesNotServed
		}
		served, conn := net.Pipe()
		go func() {
			if err := hv.visor.dmsgPty.SftpServeOwn(context.Background(), served, key.user); err != nil {
				hv.logger.WithError(err).Debug("The file session of the Files tab ended.")
			}
		}()
		return conn, nil
	}
	conn, err := SkynetFirstUIDialer(hv.dmsgC, dmsg.Addr{PK: key.pk, Port: skyenv.DmsgPtyPort}).Dial()
	if err != nil {
		return nil, err
	}
	rwc, err := pty.OpenSftpConnAs(conn, key.user)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, err
	}
	return rwc, nil
}
