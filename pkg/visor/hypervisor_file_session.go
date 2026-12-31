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
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/ui2"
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
	// link is how the session reaches the visor, or empty for this one.
	link ui2.FilesLink
	// upgraded is false for a session from before the visor had stcpr or squicr.
	upgraded bool
	// linkTried is true for a session that replaced one and got no better link.
	linkTried bool
	idle      *time.Timer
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

// Use runs f with the session of key, opened by dial when there is none or when better says
// that a new one gets a better link. A session over fileSessionWait is closed, which ends f.
func (s *fileSessions) Use(key fileSessionKey, dial func() (*fileSession, error), better func(*fileSession) bool, f func(*fileSession) error) error {
	s.mu.Lock()
	session := s.open[key]
	s.mu.Unlock()
	if session == nil || (!session.linkTried && better(session)) {
		opened, err := dial()
		switch {
		case err == nil:
			// Another request may still use the old session, which closes when idle.
			opened.linkTried = session != nil && opened.link == session.link && opened.upgraded == session.upgraded
			session = opened
			s.keep(key, session)
		case session == nil:
			return err
		}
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
	upgraded := hv.visor != nil && fastTransportUpgraded(hv.visor.tpM, key.pk)
	rwc, link, err := hv.fileSessionDial(key)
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
	session := &fileSession{Client: client, link: link, upgraded: upgraded}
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

// fileSessionDial makes a direct transport first, as the pty does. Over DMSG servers a file
// between two devices of one network can take many minutes.
func (hv *Hypervisor) fileSessionDial(key fileSessionKey) (io.ReadWriteCloser, ui2.FilesLink, error) {
	if key.pk == hv.c.PK {
		if hv.visor == nil || hv.visor.dmsgPty == nil {
			return nil, "", errUI2FilesNotServed
		}
		served, conn := net.Pipe()
		go func() {
			if err := hv.visor.dmsgPty.SftpServeOwn(context.Background(), served, key.user); err != nil {
				hv.logger.WithError(err).Debug("The file session of the Files tab ended.")
			}
		}()
		return conn, "", nil
	}
	var ensureTransport func(context.Context, cipher.PubKey) error
	if hv.visor != nil {
		ensureTransport = hv.visor.ensureDirectTransport
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileSessionWait)
	defer cancel()
	conn, err := buildDmsgptyDialer(hv.dmsgC, ensureTransport).DialStream(ctx, key.pk, skyenv.DmsgPtyPort)
	if err != nil {
		return nil, "", err
	}
	link := fileSessionLink(conn)
	hv.logger.WithField("pk", key.pk.String()).WithField("link", string(link)).Info("Opened a file session.")
	rwc, err := pty.OpenSftpConnAs(conn, key.user)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, "", err
	}
	return rwc, link, nil
}

func fileSessionLink(conn net.Conn) ui2.FilesLink {
	skynetConn, ok := conn.(interface{ Routed() bool })
	switch {
	case !ok:
		return ui2.FilesLinkDmsg
	case skynetConn.Routed():
		return ui2.FilesLinkRoute
	}
	return ui2.FilesLinkDirect
}

// fileSessionBetterLink reports whether a direct transport to the visor came up after session
// was opened without one.
func (hv *Hypervisor) fileSessionBetterLink(key fileSessionKey, session *fileSession) bool {
	if hv.visor == nil || session.link == "" {
		return false
	}
	if session.link == ui2.FilesLinkDirect {
		return !session.upgraded && fastTransportUpgraded(hv.visor.tpM, key.pk)
	}
	return hasFastTransportTo(hv.visor.tpM, key.pk)
}
