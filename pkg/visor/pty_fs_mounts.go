// Package visor pkg/visor/pty_fs_mounts.go c3-vis-core
// Keeps every pty_fs_mounts entry mounted in the background with backoff, so boot never
// waits. Editing the list applies live.
package visor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// PtyFsMountRun mounts a peer's filesystem and blocks until ctx ends or the
// mount goes away. dial opens a stream to the peer's pty port as this visor.
type PtyFsMountRun func(ctx context.Context, mount visorconfig.PtyFsMount, dial func() (net.Conn, error)) error

// ptyFsMountRetryMin is the first wait after a failed mount; it doubles up
// to ptyFsMountRetryMax.
var ptyFsMountRetryMin = 5 * time.Second

const (
	ptyFsMountRetryMax     = 5 * time.Minute
	ptyFsMountStopWait     = 5 * time.Second
	ptyFsMountDmsgDialWait = 10 * time.Second
)

// ptyFsMounts is the set of running mounts, keyed by local directory.
type ptyFsMounts struct {
	mu      sync.Mutex
	ctx     context.Context // the visor's; nil until initPtyFsMounts
	log     *logging.Logger
	running map[string]*ptyFsMountRunning
}

// ptyFsMountConn is a stream to the peer's pty port that names the transport
// it went over, for PtyFsMountRun.
type ptyFsMountConn struct {
	net.Conn
	transport string
	routed    bool
}

// TransportName returns skynet or dmsg.
func (c ptyFsMountConn) TransportName() string { return c.transport }

// TransportRouted reports whether a skynet stream goes over a route through
// other visors rather than a direct transport to the peer.
func (c ptyFsMountConn) TransportRouted() bool { return c.routed }

// skynetConnRouted reports whether a conn from dialPortSkynet went over a
// route group.
func skynetConnRouted(conn net.Conn) bool {
	if cc, ok := conn.(*connCancel); ok {
		conn = cc.Conn
	}
	rc, ok := conn.(interface{ Routed() bool })
	return ok && rc.Routed()
}

// bridgeSkynetPath names a skynet conn as "skynet direct" or "skynet route",
// or just "skynet" when the conn does not say.
func bridgeSkynetPath(conn net.Conn) string {
	if cc, ok := conn.(*connCancel); ok {
		conn = cc.Conn
	}
	rc, ok := conn.(interface{ Routed() bool })
	switch {
	case !ok:
		return visorconfig.PtyFsMountTransportSkynet
	case rc.Routed():
		return visorconfig.PtyFsMountTransportSkynet + " route"
	}
	return visorconfig.PtyFsMountTransportSkynet + " direct"
}

type ptyFsMountRunning struct {
	mount  visorconfig.PtyFsMount
	cancel context.CancelFunc
	done   chan struct{}
}

func initPtyFsMounts(ctx context.Context, v *Visor, log *logging.Logger) error {
	if v.opts.PtyFsMountRun == nil {
		return nil
	}
	v.ptyFsMounts.mu.Lock()
	v.ptyFsMounts.ctx = ctx
	v.ptyFsMounts.log = log
	v.ptyFsMounts.mu.Unlock()
	v.pushCloseStack("pty_fs_mounts", func() error {
		v.ptyFsMountsReconcile(nil)
		return nil
	})
	v.ptyFsMountsReconcile(v.conf.PtyFsMountsList())
	return nil
}

// ptyFsMountsValidate checks the list a caller wants to save.
func ptyFsMountsValidate(mounts []visorconfig.PtyFsMount) error {
	seen := make(map[string]bool, len(mounts))
	for _, m := range mounts {
		if m.PK.Null() {
			return errors.New("pty fs mount needs a pk")
		}
		if !filepath.IsAbs(m.Dir) {
			return fmt.Errorf("pty fs mount dir %q is not an absolute path", m.Dir)
		}
		switch m.Transport {
		case "", visorconfig.PtyFsMountTransportAuto, visorconfig.PtyFsMountTransportDmsg, visorconfig.PtyFsMountTransportSkynet:
		default:
			return fmt.Errorf("pty fs mount transport %q: want auto, dmsg or skynet", m.Transport)
		}
		d := filepath.Clean(m.Dir)
		if seen[d] {
			return fmt.Errorf("two pty fs mounts at %s", d)
		}
		seen[d] = true
	}
	return nil
}

// ptyFsMountsDirResolve makes relative dirs absolute against the visor's working dir.
// On Android only the last element is used, as the mount name.
func ptyFsMountsDirResolve(mounts []visorconfig.PtyFsMount) error {
	for i := range mounts {
		if mounts[i].Dir == "" || filepath.IsAbs(mounts[i].Dir) {
			continue
		}
		abs, err := filepath.Abs(mounts[i].Dir)
		if err != nil {
			return fmt.Errorf("pty fs mount dir %q: %w", mounts[i].Dir, err)
		}
		mounts[i].Dir = abs
	}
	return nil
}

// ptyFsMountsSet saves the list and starts or stops mounts to match it.
func (v *Visor) ptyFsMountsSet(mounts []visorconfig.PtyFsMount) error {
	if err := ptyFsMountsDirResolve(mounts); err != nil {
		return err
	}
	if err := ptyFsMountsValidate(mounts); err != nil {
		return err
	}
	for i := range mounts {
		mounts[i].Dir = filepath.Clean(mounts[i].Dir)
	}
	if v.opts.PtyFsMountRun == nil {
		saved := v.conf.PtyFsMountsList()
		for _, m := range mounts {
			if !slices.Contains(saved, m) {
				return visorapi.ErrPtyFsMountsNotKept
			}
		}
	}
	if err := v.conf.PtyFsMountsUpdate(mounts); err != nil {
		return err
	}
	v.ptyFsMountsReconcile(mounts)
	return nil
}

// ptyFsMountsReconcile stops mounts not in want, or changed, and starts the
// rest. Before initPtyFsMounts it does nothing: the list is mounted at start.
func (v *Visor) ptyFsMountsReconcile(want []visorconfig.PtyFsMount) {
	s := &v.ptyFsMounts
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		return
	}
	if s.running == nil {
		s.running = map[string]*ptyFsMountRunning{}
	}
	wanted := make(map[string]visorconfig.PtyFsMount, len(want))
	for _, m := range want {
		wanted[m.Dir] = m
	}
	for dir, r := range s.running {
		if m, ok := wanted[dir]; ok && m == r.mount {
			continue
		}
		r.cancel()
		select {
		case <-r.done:
		case <-time.After(ptyFsMountStopWait):
			s.log.WithField("dir", dir).Warn("pty fs mount did not stop in time")
		}
		delete(s.running, dir)
		if v.opts.PtyFsMountClear != nil {
			if err := v.opts.PtyFsMountClear(dir); err != nil {
				s.log.WithError(err).WithField("dir", dir).Warn("pty fs mount: could not unmount the stopped mount")
			}
		}
	}
	for dir, m := range wanted {
		if _, ok := s.running[dir]; ok {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		r := &ptyFsMountRunning{mount: m, cancel: cancel, done: make(chan struct{})}
		s.running[dir] = r
		go v.ptyFsMountKeep(ctx, r)
	}
}

// ptyFsMountKeep runs one mount, retrying with backoff until it ends cleanly
// or ctx ends.
func (v *Visor) ptyFsMountKeep(ctx context.Context, r *ptyFsMountRunning) {
	defer close(r.done)
	log := v.ptyFsMounts.log.WithField("dir", r.mount.Dir).WithField("pk", r.mount.PK.String())
	dialDmsg := func() (net.Conn, error) {
		if v.dmsgC == nil {
			return nil, errors.New("dmsg client not available")
		}
		// A dmsg stream: dialDmsgHTTP would try skynet first, whose forwarding
		// mux mirrors only :80, so the peer would close a pty dial.
		dctx, cancel := context.WithTimeout(ctx, ptyFsMountDmsgDialWait)
		defer cancel()
		conn, err := v.dmsgC.DialStream(dctx, dmsg.Addr{PK: r.mount.PK, Port: skyenv.DmsgPtyPort})
		if err != nil {
			return nil, err
		}
		return ptyFsMountConn{Conn: conn, transport: visorconfig.PtyFsMountTransportDmsg}, nil
	}
	dialSkynet := func() (net.Conn, error) {
		conn, err := v.dialPortSkynet(ctx, r.mount.PK, skyenv.DmsgPtyPort)
		if err != nil {
			return nil, err
		}
		return ptyFsMountConn{Conn: conn, transport: visorconfig.PtyFsMountTransportSkynet, routed: skynetConnRouted(conn)}, nil
	}
	dial := dialDmsg
	switch r.mount.Transport {
	case visorconfig.PtyFsMountTransportSkynet:
		dial = dialSkynet
	case "", visorconfig.PtyFsMountTransportAuto:
		// As `pty exec` does: skynet first, then dmsg. The mount names the
		// transport, so it can move a dmsg session to skynet later.
		dial = func() (net.Conn, error) {
			conn, err := dialSkynet()
			if err == nil {
				return conn, nil
			}
			log.WithError(err).Info("pty fs mount: skynet dial failed, trying dmsg")
			conn, derr := dialDmsg()
			if derr != nil {
				return nil, fmt.Errorf("skynet: %v; dmsg: %w", err, derr)
			}
			return conn, nil
		}
	}
	dialLogged := func() (net.Conn, error) {
		conn, err := dial()
		if err == nil {
			path := visorconfig.PtyFsMountTransportDmsg
			if mc, ok := conn.(ptyFsMountConn); ok && mc.transport == visorconfig.PtyFsMountTransportSkynet {
				path = bridgeSkynetPath(mc.Conn)
			}
			log.WithField("path", path).Info("pty fs mount: connected to the peer")
		}
		return conn, err
	}
	wait := ptyFsMountRetryMin
	for {
		err := v.opts.PtyFsMountRun(ctx, r.mount, dialLogged)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			log.Info("pty fs mount ended; it is mounted again at the next start")
			return
		}
		log.WithError(err).Warnf("pty fs mount failed, retrying in %s", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, ptyFsMountRetryMax)
	}
}
