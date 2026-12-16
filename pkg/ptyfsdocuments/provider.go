// Package ptyfsdocuments pkg/ptyfsdocuments/provider.go c3-vis-pty
//
// Serves pty fs mounts to a document provider, such as an Android
// DocumentsProvider, where no FUSE mount is possible. Each mount is one root.
// Document IDs are the escaped mount dir followed by the path under the
// remote root, so a root's top directory is "<escaped dir>/".
//
// The package is plain Go. A platform bridge (Gio JNI, or the mobile app's
// own provider) calls the Provider methods and learns of root changes
// through RootsChangedNotify.
package ptyfsdocuments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Root is one mount as a document provider root.
type Root struct {
	ID string
	// DocumentID is the ID of the root's top directory.
	DocumentID string
	Title      string
	// Summary names the peer and the remote directory.
	Summary  string
	Writable bool
}

// Document is a file or directory under a root.
type Document struct {
	ID       string
	Name     string
	Dir      bool
	Size     int64
	ModTime  time.Time
	Writable bool
}

// Provider holds the mounts being served. The zero value is not usable; use
// NewProvider.
type Provider struct {
	mu              sync.Mutex
	roots           map[string]*root
	rootsChanged    func()
	childrenChanged func(id string)
}

// NewProvider returns a Provider with no roots.
func NewProvider() *Provider {
	return &Provider{roots: map[string]*root{}}
}

// RootsChangedNotify sets f to be called after a root is added or removed.
func (p *Provider) RootsChangedNotify(f func()) {
	p.mu.Lock()
	p.rootsChanged = f
	p.mu.Unlock()
}

// ChildrenChangedNotify sets f to be called with a directory's ID when a
// listing that Children reported as ErrLoading is ready, and after Create,
// Delete, Rename or a write changed what the directory holds.
func (p *Provider) ChildrenChangedNotify(f func(id string)) {
	p.mu.Lock()
	p.childrenChanged = f
	p.mu.Unlock()
}

func (p *Provider) childrenChangedCall(id string) {
	p.mu.Lock()
	f := p.childrenChanged
	p.mu.Unlock()
	if f != nil {
		f(id)
	}
}

// ErrLoading is returned by Children for a listing still on its way. The
// listing is kept, ChildrenChangedNotify is called when it is ready, and
// the next Children call returns it.
var ErrLoading = errors.New("ptyfs documents: listing still loading")

// Android's Files app reports the provider's app as not responding when a
// call takes over 20 s (DocumentsUI DocumentsApplication.PROVIDER_ANR_TIMEOUT),
// so no provider call waits on the peer longer than providerCallWait.
var providerCallWait = 15 * time.Second

// A call that ran out of providerCallWait on a session sends one cheap
// request on it. When that gets no answer in sessionStallWait the session is
// dropped, which fails the calls stuck on it and makes the next call dial.
var sessionStallWait = 30 * time.Second

// sessionInitWait bounds the sftp handshake and remoteRootFallback after a dial.
var sessionInitWait = 30 * time.Second

// listingKeep is how long a listing that finished after its caller gave up
// waits for the next Children call.
const listingKeep = time.Minute

// ConnTransport is a session stream that names the transport it went over,
// skynet or dmsg, and whether a skynet stream went over a route through
// other visors. A dial for an auto mount returns one so the provider can
// tell a fallback from a direct skynet session.
type ConnTransport struct {
	io.ReadWriteCloser
	Transport string
	Routed    bool
}

// TransportName returns the transport the stream went over.
func (c ConnTransport) TransportName() string { return c.Transport }

// TransportRouted reports whether the stream went over a skynet route
// rather than a direct transport to the peer.
func (c ConnTransport) TransportRouted() bool { return c.Routed }

// sessionPath is how a session reaches the peer.
type sessionPath struct {
	// transport is skynet or dmsg, "" when the dial did not say.
	transport string
	// routed is set for a skynet session over a route through other visors.
	routed bool
}

// sessionPathOf returns the path a dialed stream names.
func sessionPathOf(rwc io.ReadWriteCloser) sessionPath {
	var s sessionPath
	if tn, ok := rwc.(interface{ TransportName() string }); ok {
		s.transport = tn.TransportName()
	}
	if tr, ok := rwc.(interface{ TransportRouted() bool }); ok {
		s.routed = tr.TransportRouted()
	}
	return s
}

// rank orders paths from dmsg, through a skynet route, to a direct skynet
// transport. An unnamed path ranks with dmsg.
func (s sessionPath) rank() int {
	switch {
	case s.transport == visorconfig.PtyFsMountTransportSkynet && !s.routed:
		return 2
	case s.transport == visorconfig.PtyFsMountTransportSkynet:
		return 1
	}
	return 0
}

// upgradeWanted reports whether an auto mount on s should dial again for a
// direct skynet session.
func (s sessionPath) upgradeWanted() bool {
	return s.transport == visorconfig.PtyFsMountTransportDmsg || (s.transport == visorconfig.PtyFsMountTransportSkynet && s.routed)
}

// shown is the path as the Files app summary names it.
func (s sessionPath) shown() string {
	if s.routed {
		return s.transport + " route"
	}
	return s.transport
}

// An auto mount whose session fell back to dmsg, or to a skynet route
// through other visors, dials again after sessionUpgradeWaitMin, doubling to
// sessionUpgradeWaitMax, and moves to the new session when it is better.
// A session that started before the direct transport to the peer was up
// would otherwise keep the slow path for good.
var (
	sessionUpgradeWaitMin = 30 * time.Second
	sessionUpgradeWaitMax = 5 * time.Minute
)

// root is one mount and its sftp session, opened on first use and opened
// again after it drops.
type root struct {
	id    string
	mount visorconfig.PtyFsMount
	dial  func() (io.ReadWriteCloser, error)
	// auto is set when the mount's transport is auto.
	auto            bool
	changed         func()
	childrenChanged func(id string)
	// transportShown is the transport of the last session, for Roots.
	transportShown atomic.Value

	// mu is never held across a call to the peer.
	mu sync.Mutex
	// remoteRoot is the peer folder the root shows. remoteRootChecked is set
	// once remoteRootFallback has run on a session.
	remoteRoot        string
	remoteRootChecked bool
	client            *sftp.Client
	// dialing is the dial in progress while client is nil.
	dialing *sessionDial
	// stallChecking is set while a stall check runs on client.
	stallChecking bool
	// listings holds the Children listings in progress, by path.
	listings map[string]*listing
	// path is the one client went over.
	path sessionPath
	// files counts the open Files of each client. A client replaced by a
	// skynet session is retired and closed when its last File closes.
	files   map[*sftp.Client]int
	retired map[*sftp.Client]bool
	// streams holds the stream under each client not yet closed.
	streams map[*sftp.Client]io.Closer
	// upgradeAt is when a dmsg or routed session of an auto mount dials again.
	upgradeAt   time.Time
	upgradeWait time.Duration
	upgrading   bool
	ended       bool
}

// RootRun serves m as a root until ctx ends. dial opens the peer's sftp
// subsystem. The root is listed at once; the peer is dialed on first use,
// so an unreachable peer shows as an error when browsed.
func (p *Provider) RootRun(ctx context.Context, m visorconfig.PtyFsMount, dial func() (io.ReadWriteCloser, error)) error {
	remoteRoot := path.Clean(m.RemoteRoot)
	if m.RemoteRoot == "" {
		remoteRoot = "/"
	}
	r := &root{
		id: url.PathEscape(m.Dir), mount: m, remoteRoot: remoteRoot, dial: dial,
		auto:    m.Transport == "" || m.Transport == visorconfig.PtyFsMountTransportAuto,
		changed: p.rootsChangedCall, childrenChanged: p.childrenChangedCall,
		files: map[*sftp.Client]int{}, retired: map[*sftp.Client]bool{},
		streams: map[*sftp.Client]io.Closer{}, listings: map[string]*listing{},
	}
	p.mu.Lock()
	if _, ok := p.roots[r.id]; ok {
		p.mu.Unlock()
		return fmt.Errorf("ptyfs documents: %s is served already", m.Dir)
	}
	p.roots[r.id] = r
	p.mu.Unlock()
	p.rootsChangedCall()

	<-ctx.Done()

	p.mu.Lock()
	delete(p.roots, r.id)
	p.mu.Unlock()
	r.mu.Lock()
	r.ended = true
	r.mu.Unlock()
	r.sessionDrop(nil)
	p.rootsChangedCall()
	return nil
}

func (p *Provider) rootsChangedCall() {
	p.mu.Lock()
	f := p.rootsChanged
	p.mu.Unlock()
	if f != nil {
		f()
	}
}

// Roots lists the roots, sorted by ID.
func (p *Provider) Roots() []Root {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Root, 0, len(p.roots))
	for _, r := range p.roots {
		// The transport goes first: the system picker cuts the summary to one
		// line, which the 66-character key fills.
		r.mu.Lock()
		summary := r.mount.PK.String() + ":" + r.remoteRoot
		r.mu.Unlock()
		if t, _ := r.transportShown.Load().(string); t != "" {
			summary = "over " + t + ", " + summary
		}
		out = append(out, Root{
			ID:         r.id,
			DocumentID: r.id + "/",
			Title:      "Skywire " + path.Base(r.mount.Dir),
			Summary:    summary,
			Writable:   !r.mount.ReadOnly,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// resolve splits a document ID into its root and its path under the root,
// which starts with "/".
func (p *Provider) resolve(id string) (*root, string, error) {
	i := strings.IndexByte(id, '/')
	if i < 0 {
		return nil, "", fmt.Errorf("ptyfs documents: bad document id %q", id)
	}
	p.mu.Lock()
	r := p.roots[id[:i]]
	p.mu.Unlock()
	if r == nil {
		return nil, "", fmt.Errorf("ptyfs documents: no root for %q: %w", id, fs.ErrNotExist)
	}
	return r, path.Clean(id[i:]), nil
}

func (r *root) remote(rel string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return path.Join(r.remoteRoot, rel)
}

// remoteRootAndroidShared is the shared storage of an Android peer, the
// folder its Files app shows.
const remoteRootAndroidShared = "/storage/emulated/0"

// remoteRootFallback moves a root of "/" when the peer may not list "/", as an
// Android app may not: to the peer's shared storage, else, when the app may
// not read that either, to the peer's working folder, the app's own files.
// pty fs mount does the same.
func (r *root) remoteRootFallback(c *sftp.Client) {
	r.mu.Lock()
	checked := r.remoteRootChecked || r.remoteRoot != "/"
	r.mu.Unlock()
	if checked {
		return
	}
	_, err := c.ReadDir("/")
	if sessionLost(err) {
		return
	}
	fallback := ""
	if errors.Is(err, fs.ErrPermission) {
		fallback, err = remoteRootReadable(c)
		if sessionLost(err) {
			return
		}
		log := logging.MustGetLogger("ptyfs_documents").WithField("pk", r.mount.PK.String())
		switch {
		case fallback == "":
			log.WithError(err).Warn("The peer may not list / and has no readable shared storage or working folder; mount a folder it allows.")
		case err != nil:
			log.WithError(err).WithField("remote_root", fallback).Info("The peer may not list / or its shared storage; showing its working folder.")
		default:
			log.WithField("remote_root", fallback).Info("The peer may not list /; showing its shared storage.")
		}
	}
	r.mu.Lock()
	r.remoteRootChecked = true
	if fallback != "" {
		r.remoteRoot = fallback
	}
	r.mu.Unlock()
}

// remoteRootReadable returns the peer's shared storage when it can be listed,
// else its working folder when that is not "/" and can be listed, with the
// error that ruled the shared storage out.
func remoteRootReadable(c *sftp.Client) (string, error) {
	_, sharedErr := c.ReadDir(remoteRootAndroidShared)
	if sharedErr == nil {
		return remoteRootAndroidShared, nil
	}
	if sessionLost(sharedErr) {
		return "", sharedErr
	}
	wd, err := c.Getwd()
	if err != nil || wd == "/" || wd == "" {
		return "", sharedErr
	}
	if _, err := c.ReadDir(wd); err != nil {
		return "", sharedErr
	}
	return wd, fmt.Errorf("shared storage %s: %w", remoteRootAndroidShared, sharedErr)
}

func (r *root) documentID(rel string) string {
	if rel == "/" {
		return r.id + "/"
	}
	return r.id + rel
}

func (r *root) document(rel string, fi os.FileInfo) Document {
	name := path.Base(rel)
	if rel == "/" {
		name = path.Base(r.mount.Dir)
	}
	return Document{
		ID:       r.documentID(rel),
		Name:     name,
		Dir:      fi.IsDir(),
		Size:     fi.Size(),
		ModTime:  fi.ModTime(),
		Writable: !r.mount.ReadOnly,
	}
}

// sessionOpen dials the peer and opens an sftp session, and returns the
// stream under it and the path the dial names.
func (r *root) sessionOpen() (*sftp.Client, io.Closer, sessionPath, error) {
	rwc, err := r.dial()
	if err != nil {
		return nil, nil, sessionPath{}, fmt.Errorf("ptyfs documents: dial %s: %w", r.mount.PK, err)
	}
	// A peer that never answers the handshake would hold the dial forever.
	initTimer := time.AfterFunc(sessionInitWait, func() { _ = rwc.Close() }) //nolint:errcheck
	// Concurrent writes pipeline a buffered File write instead of paying a
	// round trip per 32 KB packet.
	c, err := sftp.NewClientPipe(rwc, rwc, sftp.UseConcurrentWrites(true))
	if err == nil {
		r.remoteRootFallback(c)
	}
	if !initTimer.Stop() {
		if err == nil {
			clientClose(c, rwc)
		}
		return nil, nil, sessionPath{}, fmt.Errorf("ptyfs documents: %s did not finish the sftp handshake in %s", r.mount.PK, sessionInitWait)
	}
	if err != nil {
		_ = rwc.Close() //nolint:errcheck
		return nil, nil, sessionPath{}, fmt.Errorf("ptyfs documents: sftp handshake with %s: %w", r.mount.PK, err)
	}
	return c, rwc, sessionPathOf(rwc), nil
}

// clientClose closes c and its stream without waiting. sftp's Close takes
// the lock that a write stuck on a stalled stream holds, so the stream is
// closed first to fail that write.
func clientClose(c *sftp.Client, stream io.Closer) {
	go func() {
		if stream != nil {
			_ = stream.Close() //nolint:errcheck
		}
		_ = c.Close() //nolint:errcheck
	}()
}

// sessionClose closes c. r.mu is held.
func (r *root) sessionClose(c *sftp.Client) {
	clientClose(c, r.streams[c])
	delete(r.streams, c)
}

// sessionDial is a dial in progress. Every call that needs the session while
// it runs waits for it and gets its error.
type sessionDial struct {
	done chan struct{}
	err  error
}

// callBounded runs op and waits for it at most providerCallWait. An op still
// running then is left to finish, drop gets its result, and the session is
// checked for a stall.
func callBounded[T any](r *root, op func() (T, error), drop func(T)) (T, error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	var mu sync.Mutex
	abandoned := false
	go func() {
		v, err := op()
		mu.Lock()
		gone := abandoned
		if !gone {
			done <- result{v, err}
		}
		mu.Unlock()
		if gone && err == nil && drop != nil {
			drop(v)
		}
	}()
	t := time.NewTimer(providerCallWait)
	defer t.Stop()
	select {
	case res := <-done:
		return res.v, res.err
	case <-t.C:
	}
	mu.Lock()
	select {
	case res := <-done:
		mu.Unlock()
		return res.v, res.err
	default:
	}
	abandoned = true
	mu.Unlock()
	r.sessionStallCheck()
	var zero T
	return zero, fmt.Errorf("ptyfs documents: %s did not answer in %s", r.mount.PK, providerCallWait)
}

// sessionStallCheck sends one request on the session and drops the session
// when it gets no answer in sessionStallWait.
func (r *root) sessionStallCheck() {
	r.mu.Lock()
	c := r.client
	if c == nil || r.stallChecking {
		r.mu.Unlock()
		return
	}
	r.stallChecking = true
	r.mu.Unlock()
	go func() {
		answered := make(chan error, 1)
		go func() {
			_, err := c.Getwd()
			answered <- err
		}()
		select {
		case err := <-answered:
			if sessionLost(err) {
				r.sessionDrop(c)
			}
		case <-time.After(sessionStallWait):
			r.sessionDrop(c)
		}
		r.mu.Lock()
		r.stallChecking = false
		r.mu.Unlock()
	}()
}

// sessionSet makes c, over stream, the session. r.mu is held.
func (r *root) sessionSet(c *sftp.Client, stream io.Closer, sp sessionPath) {
	if old := r.client; old != nil {
		if r.files[old] == 0 {
			r.sessionClose(old)
		} else {
			r.retired[old] = true
		}
	}
	r.streams[c] = stream
	r.client, r.path = c, sp
	r.transportShown.Store(sp.shown())
	if r.auto && sp.upgradeWanted() {
		r.upgradeWait = sessionUpgradeWaitMin
		r.upgradeAt = time.Now().Add(r.upgradeWait)
	}
}

// session returns the session, dialing when there is none. Only the first
// caller dials; the others wait for that dial without holding r.mu.
func (r *root) session() (*sftp.Client, error) {
	r.mu.Lock()
	if r.client != nil {
		c := r.client
		upgrade := r.auto && r.path.upgradeWanted() && !r.upgrading && time.Now().After(r.upgradeAt)
		r.upgrading = r.upgrading || upgrade
		r.mu.Unlock()
		if upgrade {
			go r.sessionUpgrade()
		}
		return c, nil
	}
	if d := r.dialing; d != nil {
		r.mu.Unlock()
		<-d.done
		if d.err != nil {
			return nil, d.err
		}
		return r.session()
	}
	d := &sessionDial{done: make(chan struct{})}
	r.dialing = d
	r.mu.Unlock()

	c, stream, sp, err := r.sessionOpen()
	r.mu.Lock()
	r.dialing = nil
	if err == nil && r.ended {
		clientClose(c, stream)
		c, err = nil, fmt.Errorf("ptyfs documents: %s is unmounted: %w", r.mount.Dir, fs.ErrNotExist)
	}
	if err == nil {
		r.sessionSet(c, stream, sp)
	}
	d.err = err
	close(d.done)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r.changed()
	return c, nil
}

// sessionUpgrade dials again for an auto mount on dmsg or a skynet route and
// moves to the new session when its path ranks higher. Open files stay on
// the old one.
func (r *root) sessionUpgrade() {
	c, stream, sp, err := r.sessionOpen()
	r.mu.Lock()
	r.upgrading = false
	if err != nil || sp.rank() <= r.path.rank() || r.ended || r.client == nil {
		r.upgradeWait = min(2*r.upgradeWait, sessionUpgradeWaitMax)
		r.upgradeAt = time.Now().Add(r.upgradeWait)
		r.mu.Unlock()
		if c != nil {
			clientClose(c, stream)
		}
		return
	}
	r.sessionSet(c, stream, sp)
	r.mu.Unlock()
	r.changed()
}

// sessionDrop closes the session if it is still c, or whatever it is when c
// is nil.
func (r *root) sessionDrop(c *sftp.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil && (c == nil || r.client == c) {
		r.sessionClose(r.client)
		r.client = nil
	}
}

// fileOpened counts an open File on c.
func (r *root) fileOpened(c *sftp.Client) {
	r.mu.Lock()
	r.files[c]++
	r.mu.Unlock()
}

// fileClosed uncounts a File on c and closes c when it was retired and this
// was its last File.
func (r *root) fileClosed(c *sftp.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[c]--
	if r.files[c] > 0 {
		return
	}
	delete(r.files, c)
	if r.retired[c] {
		delete(r.retired, c)
		r.sessionClose(c)
	}
}

// sessionLost reports whether err means the session is gone rather than
// that the operation failed.
func sessionLost(err error) bool {
	if err == nil {
		return false
	}
	var se *sftp.StatusError
	if errors.As(err, &se) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrExist) {
		return false
	}
	return true
}

// do runs op on the session, once more on a new session when it dropped.
func (r *root) do(op func(c *sftp.Client) error) error {
	for attempt := 0; ; attempt++ {
		c, err := r.session()
		if err != nil {
			return err
		}
		err = op(c)
		if !sessionLost(err) || attempt > 0 {
			return err
		}
		r.sessionDrop(c)
	}
}

// Document describes the document id.
func (p *Provider) Document(id string) (Document, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return Document{}, err
	}
	if rel == "/" {
		// The picker asks for the top before listing it; answering without
		// the peer lets it show the listing's loading state.
		return Document{ID: r.documentID(rel), Name: path.Base(r.mount.Dir), Dir: true, Writable: !r.mount.ReadOnly}, nil
	}
	return callBounded(r, func() (Document, error) {
		var d Document
		err := r.do(func(c *sftp.Client) error {
			fi, err := c.Stat(r.remote(rel))
			if err != nil {
				return err
			}
			d = r.document(rel, fi)
			return nil
		})
		return d, err
	}, nil)
}

// listing is a Children listing in progress or done.
type listing struct {
	done chan struct{}
	docs []Document
	err  error
	// late is set when a caller gave up waiting, so the result is kept for
	// the next call.
	late       bool
	finishedAt time.Time
}

// Children lists the directory id. A listing that takes longer than
// providerCallWait returns ErrLoading; see ErrLoading.
func (p *Provider) Children(id string) ([]Document, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	l := r.listings[rel]
	if l != nil && l.late && !l.finishedAt.IsZero() {
		delete(r.listings, rel)
		if time.Since(l.finishedAt) < listingKeep {
			r.mu.Unlock()
			return l.docs, l.err
		}
		l = nil
	}
	if l == nil {
		l = &listing{done: make(chan struct{})}
		r.listings[rel] = l
		go r.listingRun(rel, l)
	}
	r.mu.Unlock()

	t := time.NewTimer(providerCallWait)
	defer t.Stop()
	select {
	case <-l.done:
	case <-t.C:
	}
	r.mu.Lock()
	select {
	case <-l.done:
		if r.listings[rel] == l {
			delete(r.listings, rel)
		}
		r.mu.Unlock()
		return l.docs, l.err
	default:
	}
	l.late = true
	r.mu.Unlock()
	r.sessionStallCheck()
	return nil, ErrLoading
}

// listingRun lists rel into l, and when a caller gave up waiting, tells the
// system to ask again.
func (r *root) listingRun(rel string, l *listing) {
	docs, err := r.children(rel)
	r.mu.Lock()
	l.docs, l.err, l.finishedAt = docs, err, time.Now()
	close(l.done)
	late := l.late
	if !late && r.listings[rel] == l {
		delete(r.listings, rel)
	}
	r.mu.Unlock()
	if late {
		r.childrenChanged(r.documentID(rel))
	}
}

// parentChanged tells the system to list the directory holding rel again, as
// a client keeps showing its old listing until told. A listing begun before
// the change is not given to the next Children call.
func (r *root) parentChanged(rel string) {
	parent := path.Dir(rel)
	r.mu.Lock()
	delete(r.listings, parent)
	r.mu.Unlock()
	r.childrenChanged(r.documentID(parent))
}

func (r *root) children(rel string) ([]Document, error) {
	var out []Document
	err := r.do(func(c *sftp.Client) error {
		fis, err := c.ReadDir(r.remote(rel))
		if err != nil {
			return err
		}
		out = make([]Document, 0, len(fis))
		for _, fi := range fis {
			if fi.Mode()&fs.ModeSymlink != 0 {
				// Show what the link points at, as a file manager expects.
				if st, err := c.Stat(r.remote(path.Join(rel, fi.Name()))); err == nil {
					fi = st
				}
			}
			out = append(out, r.document(path.Join(rel, fi.Name()), fi))
		}
		return nil
	})
	return out, err
}

// The Android proxy file descriptor calls back with small chunks, and each
// sftp call costs a round trip, so File batches writes and reads ahead.
const (
	fileWriteBehindSize = 1 << 20
	fileReadAheadMin    = 128 << 10
	fileReadAheadMax    = 1 << 20
)

// File is an open document. Sequential writes are held in a buffer of up to
// fileWriteBehindSize and sent as one pipelined write; an error from that
// write is returned by the next call. Sequential reads fetch a window that
// grows to fileReadAheadMax and serve later reads from it.
type File struct {
	f        *sftp.File
	writable bool
	// root and client are where Close uncounts the file. rel is its path
	// under the root.
	root   *root
	client *sftp.Client
	rel    string

	mu sync.Mutex
	// writeBuf holds bytes not yet sent, for the range starting at writeOff.
	writeBuf []byte
	writeOff int64
	// writeErr is the error of a write already reported as done.
	writeErr error
	// readBuf is the window read at readOff; readEOF marks it as ending the file.
	readBuf []byte
	readOff int64
	readEOF bool
	// readNext is where the last read ended, and readAhead the window size
	// a read starting there fetches.
	readNext  int64
	readAhead int
}

// writeFlush sends the buffered writes. f.mu is held.
func (f *File) writeFlush() error {
	if f.writeErr != nil {
		return f.writeErr
	}
	if len(f.writeBuf) == 0 {
		return nil
	}
	_, err := f.f.WriteAt(f.writeBuf, f.writeOff)
	f.writeBuf = f.writeBuf[:0]
	if err != nil {
		f.writeErr = err
	}
	return err
}

// Size returns the file's current size.
func (f *File) Size() (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.writeFlush(); err != nil {
		return 0, err
	}
	fi, err := f.f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// ReadAt reads at off. It returns io.EOF at the end, as io.ReaderAt does.
func (f *File) ReadAt(b []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.writeFlush(); err != nil {
		return 0, err
	}
	if n, ok, err := f.readWindow(b, off); ok {
		f.readNext = off + int64(n)
		return n, err
	}
	if off == f.readNext {
		f.readAhead = min(max(2*f.readAhead, fileReadAheadMin), fileReadAheadMax)
	} else {
		f.readAhead = 0
	}
	if f.readAhead <= len(b) {
		n, err := f.f.ReadAt(b, off)
		f.readNext = off + int64(n)
		return n, err
	}
	buf := f.readBuf[:0]
	if cap(buf) < f.readAhead {
		buf = make([]byte, f.readAhead)
	}
	buf = buf[:f.readAhead]
	n, err := f.f.ReadAt(buf, off)
	if err != nil && err != io.EOF {
		f.readBuf = f.readBuf[:0]
		return 0, err
	}
	f.readBuf, f.readOff, f.readEOF = buf[:n], off, err == io.EOF
	n, _, err = f.readWindow(b, off)
	f.readNext = off + int64(n)
	return n, err
}

// readWindow serves b at off from the read-ahead window, when the window
// holds all of it or holds the end of the file. f.mu is held.
func (f *File) readWindow(b []byte, off int64) (int, bool, error) {
	end := f.readOff + int64(len(f.readBuf))
	if off < f.readOff || off > end || len(f.readBuf) == 0 && !f.readEOF {
		return 0, false, nil
	}
	n := copy(b, f.readBuf[off-f.readOff:])
	if n == len(b) {
		return n, true, nil
	}
	if f.readEOF {
		return n, true, io.EOF
	}
	return 0, false, nil
}

// WriteAt writes at off. The write may be held back until the next call.
func (f *File) WriteAt(b []byte, off int64) (int, error) {
	if !f.writable {
		return 0, fs.ErrPermission
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readBuf, f.readEOF = f.readBuf[:0], false
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if len(f.writeBuf) > 0 && off != f.writeOff+int64(len(f.writeBuf)) {
		if err := f.writeFlush(); err != nil {
			return 0, err
		}
	}
	if len(f.writeBuf) == 0 {
		if len(b) >= fileWriteBehindSize {
			return f.f.WriteAt(b, off)
		}
		f.writeOff = off
	}
	f.writeBuf = append(f.writeBuf, b...)
	if len(f.writeBuf) >= fileWriteBehindSize {
		if err := f.writeFlush(); err != nil {
			// The caller's bytes were not written; earlier ones were reported done.
			return 0, err
		}
	}
	return len(b), nil
}

// Writable reports whether the file was opened for writing.
func (f *File) Writable() bool { return f.writable }

// Sync sends buffered writes and flushes the file on the peer. A peer
// without fsync support is not an error, there is nothing more to do there.
func (f *File) Sync() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.writeFlush(); err != nil {
		return err
	}
	err := f.f.Sync()
	var se *sftp.StatusError
	if errors.As(err, &se) && se.FxCode() == sftp.ErrSSHFxOpUnsupported {
		return nil
	}
	return err
}

// Close sends buffered writes and closes the file. It returns the first
// write error not yet reported. Closing a file opened for writing lists its
// directory again, for the new size and time.
func (f *File) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	err := f.writeFlush()
	if cerr := f.f.Close(); err == nil {
		err = cerr
	}
	if f.root != nil {
		f.root.fileClosed(f.client)
		if f.writable {
			f.root.parentChanged(f.rel)
		}
		f.root = nil
	}
	return err
}

// openFlags maps an Android open mode ("r", "w", "wt", "wa", "rw", "rwt") to
// os flags. "w" alone truncates, as the platform's own providers do.
func openFlags(mode string) (int, bool, error) {
	read := strings.Contains(mode, "r")
	write := strings.Contains(mode, "w")
	var flags int
	switch {
	case read && write:
		flags = os.O_RDWR
	case write:
		flags = os.O_WRONLY
	case read:
		flags = os.O_RDONLY
	default:
		return 0, false, fmt.Errorf("ptyfs documents: bad open mode %q", mode)
	}
	if strings.Contains(mode, "t") || mode == "w" {
		flags |= os.O_TRUNC
	}
	if strings.Contains(mode, "a") {
		flags |= os.O_APPEND
	}
	return flags, write, nil
}

// Open opens the document id with an Android open mode.
func (p *Provider) Open(id, mode string) (*File, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return nil, err
	}
	flags, write, err := openFlags(mode)
	if err != nil {
		return nil, err
	}
	if write && r.mount.ReadOnly {
		return nil, fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	return callBounded(r, func() (*File, error) {
		var f *sftp.File
		var client *sftp.Client
		err := r.do(func(c *sftp.Client) error {
			// Counted first, so the session is not closed under the open.
			r.fileOpened(c)
			var err error
			if f, err = c.OpenFile(r.remote(rel), flags); err != nil {
				r.fileClosed(c)
			}
			client = c
			return err
		})
		if err != nil {
			return nil, err
		}
		return &File{f: f, writable: write, root: r, client: client, rel: rel}, nil
	}, func(f *File) { _ = f.Close() }) //nolint:errcheck
}

func nameCheck(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return fmt.Errorf("ptyfs documents: bad name %q", name)
	}
	return nil
}

// Create makes a file, or a directory when dir is set, named name in the
// directory parentID, and returns its ID.
func (p *Provider) Create(parentID, name string, dir bool) (string, error) {
	r, rel, err := p.resolve(parentID)
	if err != nil {
		return "", err
	}
	if err := nameCheck(name); err != nil {
		return "", err
	}
	if r.mount.ReadOnly {
		return "", fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	child := path.Join(rel, name)
	_, err = callBounded(r, func() (struct{}, error) {
		err := r.do(func(c *sftp.Client) error {
			if dir {
				return c.Mkdir(r.remote(child))
			}
			f, err := c.OpenFile(r.remote(child), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
			if err != nil {
				return err
			}
			return f.Close()
		})
		if err == nil {
			r.parentChanged(child)
		}
		return struct{}{}, err
	}, nil)
	if err != nil {
		return "", err
	}
	return r.documentID(child), nil
}

// Delete removes the document id, a directory with all it holds.
func (p *Provider) Delete(id string) error {
	r, rel, err := p.resolve(id)
	if err != nil {
		return err
	}
	if rel == "/" {
		return errors.New("ptyfs documents: the root itself cannot be deleted")
	}
	if r.mount.ReadOnly {
		return fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	_, err = callBounded(r, func() (struct{}, error) {
		err := r.do(func(c *sftp.Client) error { return c.RemoveAll(r.remote(rel)) })
		if err == nil {
			r.parentChanged(rel)
		}
		return struct{}{}, err
	}, nil)
	return err
}

// Rename gives the document id a new name in the same directory and returns
// its new ID.
func (p *Provider) Rename(id, name string) (string, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return "", err
	}
	if err := nameCheck(name); err != nil {
		return "", err
	}
	if rel == "/" {
		return "", errors.New("ptyfs documents: the root itself cannot be renamed")
	}
	if r.mount.ReadOnly {
		return "", fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	to := path.Join(path.Dir(rel), name)
	_, err = callBounded(r, func() (struct{}, error) {
		err := r.do(func(c *sftp.Client) error { return c.Rename(r.remote(rel), r.remote(to)) })
		if err == nil {
			r.parentChanged(to)
		}
		return struct{}{}, err
	}, nil)
	if err != nil {
		return "", err
	}
	return r.documentID(to), nil
}

// IsChild reports whether id is inside the directory parentID, at any depth.
func (p *Provider) IsChild(parentID, id string) bool {
	pr, prel, err := p.resolve(parentID)
	if err != nil {
		return false
	}
	r, rel, err := p.resolve(id)
	if err != nil || r != pr {
		return false
	}
	if prel == "/" {
		return true
	}
	return strings.HasPrefix(rel, prel+"/")
}
