// Package pty pkg/pty/rsync_stream.go c3-vis-pty
package pty

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// RsyncURI is the dispatch key of the rsync subsystem.
const RsyncURI = "dmsgpty/rsync"

// The frames of an rsync stream: a kind byte, a length and the content. ssh
// keeps stdout, stderr and the exit code apart in the same way.
const (
	rsyncFrameRequest = iota
	rsyncFrameBytes
	rsyncFrameMessage
	rsyncFrameEnd
)

const (
	rsyncFrameMax   = 64 << 10
	rsyncPendingMax = 256 << 10
	// rsyncEndWait bounds how long one side waits for the last frame of the other.
	rsyncEndWait = 15 * time.Second
)

// RsyncRequest names what the server side of rsync works on.
type RsyncRequest struct {
	Options []string // as rsync gives them to its server
	Paths   []string
}

// RsyncStream carries the rsync protocol. Small writes are joined, as a pipe
// to ssh would, since rsync writes many numbers of four bytes.
type RsyncStream struct {
	conn     io.ReadWriteCloser
	reader   *bufio.Reader
	messages io.Writer

	unread []byte
	ended  bool
	result error

	frameMu sync.Mutex

	mu        sync.Mutex
	changed   *sync.Cond
	pending   []byte
	finishing bool
	writeErr  error
	pumpDone  chan struct{}
}

func newRsyncStream(conn io.ReadWriteCloser, messages io.Writer) *RsyncStream {
	s := &RsyncStream{
		conn:     conn,
		reader:   bufio.NewReaderSize(conn, rsyncFrameMax),
		messages: messages,
		pumpDone: make(chan struct{}),
	}
	s.changed = sync.NewCond(&s.mu)
	return s
}

// OpenRsyncConn asks the pty host on conn to run the server side of rsync, as
// user when that is set. messages gets what the server has to say.
func OpenRsyncConn(conn net.Conn, user string, request RsyncRequest, messages io.Writer) (*RsyncStream, error) {
	if conn.SetDeadline(time.Now().Add(sftpHandshakeTimeout)) == nil {
		defer conn.SetDeadline(time.Time{}) //nolint:errcheck
	}
	if err := writeRequest(conn, SubsystemURIForUser(RsyncURI, user)); err != nil {
		return nil, err
	}
	if err := readResponse(conn); err != nil {
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			return nil, fmt.Errorf("the other visor did not answer in %s: %w", sftpHandshakeTimeout, err)
		case user != "":
			return nil, fmt.Errorf("the other visor refused rsync as user %q: its pty.key_access may not list that user for this visor's key, or it is older than 1.3.139: %w", user, err)
		}
		return nil, fmt.Errorf("the other visor refused rsync: its pty whitelist may lack this visor's key, or it is older than 1.3.139: %w", err)
	}
	s := newRsyncStream(conn, messages)
	content, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if err := s.writeFrame(rsyncFrameRequest, content); err != nil {
		return nil, err
	}
	go s.pump()
	return s, nil
}

// AcceptRsync reads the request of the client on conn.
func AcceptRsync(conn io.ReadWriteCloser) (*RsyncStream, RsyncRequest, error) {
	s := newRsyncStream(conn, io.Discard)
	var request RsyncRequest
	kind, content, err := s.readFrame()
	if err != nil {
		return nil, request, err
	}
	if kind != rsyncFrameRequest {
		return nil, request, fmt.Errorf("the first rsync frame is of kind %d", kind)
	}
	if err := json.Unmarshal(content, &request); err != nil {
		return nil, request, err
	}
	go s.pump()
	return s, request, nil
}

func (s *RsyncStream) writeFrame(kind byte, content []byte) error {
	if len(content) > rsyncFrameMax {
		return fmt.Errorf("an rsync frame of %d bytes is too long", len(content))
	}
	frame := make([]byte, 0, 5+len(content))
	frame = append(frame, kind)
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(content))) //nolint:gosec // checked above
	frame = append(frame, content...)
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	_, err := s.conn.Write(frame)
	return err
}

func (s *RsyncStream) readFrame() (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(s.reader, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length > rsyncFrameMax {
		return 0, nil, fmt.Errorf("an rsync frame of %d bytes is too long", length)
	}
	content := make([]byte, length)
	_, err := io.ReadFull(s.reader, content)
	return header[0], content, err
}

// Read returns the rsync bytes of the other side, and io.EOF after its end.
func (s *RsyncStream) Read(p []byte) (int, error) {
	for len(s.unread) == 0 {
		if s.ended {
			return 0, io.EOF
		}
		kind, content, err := s.readFrame()
		if err != nil {
			return 0, err
		}
		switch kind {
		case rsyncFrameBytes:
			s.unread = content
		case rsyncFrameMessage:
			_, _ = io.WriteString(s.messages, rsyncMessagePrintable(content)) //nolint:errcheck
		case rsyncFrameEnd:
			s.ended = true
			if len(content) > 0 {
				s.result = errors.New(rsyncMessagePrintable(content))
			}
		default:
			return 0, fmt.Errorf("unknown rsync frame kind %d", kind)
		}
	}
	n := copy(p, s.unread)
	s.unread = s.unread[n:]
	return n, nil
}

// rsyncMessagePrintable keeps the other side from controlling the terminal.
func rsyncMessagePrintable(content []byte) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' || r >= 0x7f && r < 0xa0 {
			return '?'
		}
		return r
	}, string(content))
}

// Write queues p. An error of an earlier write shows in a later one.
func (s *RsyncStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.pending) >= rsyncPendingMax && s.writeErr == nil && !s.finishing {
		s.changed.Wait()
	}
	if s.writeErr != nil {
		return 0, s.writeErr
	}
	if s.finishing {
		return 0, io.ErrClosedPipe
	}
	s.pending = append(s.pending, p...)
	s.changed.Broadcast()
	return len(p), nil
}

// pump writes what is queued until the stream finishes.
func (s *RsyncStream) pump() {
	defer close(s.pumpDone)
	for {
		s.mu.Lock()
		for len(s.pending) == 0 && !s.finishing {
			s.changed.Wait()
		}
		queued := s.pending
		s.pending = nil
		s.changed.Broadcast()
		s.mu.Unlock()
		if len(queued) == 0 {
			return
		}
		for len(queued) > 0 {
			n := min(len(queued), rsyncFrameMax)
			if err := s.writeFrame(rsyncFrameBytes, queued[:n]); err != nil {
				s.mu.Lock()
				s.writeErr = err
				s.pending = nil
				s.changed.Broadcast()
				s.mu.Unlock()
				return
			}
			queued = queued[n:]
		}
	}
}

// Messages returns a writer for the server to tell the client something.
func (s *RsyncStream) Messages() io.WriteCloser { return rsyncMessages{s} }

type rsyncMessages struct{ stream *RsyncStream }

func (m rsyncMessages) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0; {
		n := min(len(rest), rsyncFrameMax)
		if err := m.stream.writeFrame(rsyncFrameMessage, rest[:n]); err != nil {
			return 0, err
		}
		rest = rest[n:]
	}
	return len(p), nil
}

func (rsyncMessages) Close() error { return nil }

// Finish sends what is queued and result, waits for the end of the other side
// and closes the stream. It returns the result of the other side.
func (s *RsyncStream) Finish(result error) error {
	defer s.conn.Close()                                                 //nolint:errcheck
	limit := time.AfterFunc(rsyncEndWait, func() { _ = s.conn.Close() }) //nolint:errcheck
	defer limit.Stop()

	// Both sides may finish at once, so read while the last frames go out.
	drained := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, s)
		drained <- err
	}()

	s.mu.Lock()
	s.finishing = true
	s.changed.Broadcast()
	s.mu.Unlock()
	<-s.pumpDone

	var last []byte
	if result != nil {
		last = []byte(result.Error())
		last = last[:min(len(last), rsyncFrameMax)]
	}
	writeErr := s.writeFrame(rsyncFrameEnd, last)
	if err := <-drained; err != nil {
		return fmt.Errorf("the other side did not say how it ended: %w", errors.Join(err, writeErr))
	}
	return s.result
}

// Close ends the stream at once. rsync calls it when a transfer fails.
func (s *RsyncStream) Close() error { return s.conn.Close() }
