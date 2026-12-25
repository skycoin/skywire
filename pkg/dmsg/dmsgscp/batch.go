// Package dmsgscp pkg/dmsg/dmsgscp/batch.go c3-net-dmsg
//
// SOURCE and SINK wait for the other side three times a file, which is most of
// the time of a small one. GET and PUT do not wait, so a client sends many of
// them at once and reads the answers in the same order.
//
//	GET <path>\n                         answer: C-record and payload
//	PUT <octal-mode> <size> <path>\n and payload   answer: ack
//
// Either is answered with a fatal line instead when the host refuses, and the
// next request follows. The payload of a refused PUT is dropped.
package dmsgscp

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/logging"
)

const (
	// batchFileSize is the largest file that goes in a batch. A refusal of a
	// larger one should come before its payload.
	batchFileSize = 256 << 10
	// batchSize and batchItems end a batch.
	batchSize  = 4 << 20
	batchItems = 128
)

// fileReceive writes size bytes of r to p. refused is a failure to make the
// file, after which the payload is dropped, so the stream stays in step.
func fileReceive(p string, mode os.FileMode, size int64, r io.Reader, copyTo func(io.Writer, io.Reader, int64) (int64, error)) (refused, err error) {
	if mode &= 0700; mode == 0 {
		mode = 0600
	}
	refused = os.MkdirAll(filepath.Dir(p), 0700)
	var f *os.File
	if refused == nil {
		f, refused = os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode) //nolint:gosec // the callers check the path
	}
	if refused != nil {
		_, err = copyTo(io.Discard, r, size)
		return refused, err
	}
	_, err = copyTo(f, r, size)
	if cerr := f.Close(); err == nil && cerr != nil {
		refused = cerr
	}
	if err != nil || refused != nil {
		_ = os.Remove(p) //nolint:errcheck // a part of a file is of no use
	}
	return refused, err
}

func (h *Host) serveGet(log logging.FieldLogger, conn net.Conn, name string) bool {
	safePath, err := ResolveSafePath(h.rootDir, name)
	if err != nil {
		return WriteFatal(conn, "bad path: "+err.Error()) == nil
	}
	f, err := os.Open(safePath) //nolint:gosec // path validated by ResolveSafePath
	if err != nil {
		return WriteFatal(conn, "open: "+err.Error()) == nil
	}
	defer f.Close() //nolint:errcheck
	info, err := f.Stat()
	if err != nil {
		return WriteFatal(conn, "stat: "+err.Error()) == nil
	}
	if info.IsDir() {
		return WriteFatal(conn, errFolder.Error()) == nil
	}
	if err := WriteFileHeader(conn, info.Mode(), info.Size(), filepath.Base(name)); err != nil {
		return false
	}
	if _, err := copyNIdle(conn, f, info.Size(), conn, DefaultIdleTimeout); err != nil {
		log.WithError(err).Debug("dmsgscp: GET failed.")
		return false
	}
	log.WithField("path", safePath).WithField("bytes", info.Size()).Debug("dmsgscp: GET complete.")
	return true
}

func (h *Host) servePut(log logging.FieldLogger, conn net.Conn, r *bufio.Reader, request string) bool {
	parts := strings.SplitN(request, " ", 3)
	if len(parts) != 3 {
		_ = WriteFatal(conn, "malformed PUT") //nolint:errcheck
		return false
	}
	mode, modeErr := strconv.ParseUint(parts[0], 8, 32)
	size, sizeErr := strconv.ParseInt(parts[1], 10, 64)
	if modeErr != nil || sizeErr != nil || size < 0 {
		_ = WriteFatal(conn, "malformed PUT") //nolint:errcheck
		return false
	}
	copyTo := func(dst io.Writer, src io.Reader, n int64) (int64, error) {
		return copyNIdle(dst, src, n, conn, DefaultIdleTimeout)
	}
	safePath, err := ResolveSafePath(h.rootDir, parts[2])
	if err != nil {
		if _, cerr := copyTo(io.Discard, r, size); cerr != nil {
			return false
		}
		return WriteFatal(conn, "bad path: "+err.Error()) == nil
	}
	refused, err := fileReceive(safePath, os.FileMode(mode), size, r, copyTo)
	if err != nil {
		log.WithError(err).Debug("dmsgscp: PUT failed.")
		return false
	}
	if refused != nil {
		return WriteFatal(conn, "write: "+refused.Error()) == nil
	}
	log.WithField("path", safePath).WithField("bytes", size).Debug("dmsgscp: PUT complete.")
	return WriteAck(conn) == nil
}

// batchRequest is one request of a batch and what reads its answer.
type batchRequest struct {
	line    string
	payload []byte
	answer  func() error
}

// batchRun sends the requests while it reads their answers. done gets the
// outcome of each, and its error ends the batch.
func (c *Client) batchRun(requests []batchRequest, done func(i int, err error) error) error {
	if c.conn == nil {
		return errClientClosed
	}
	sent := make(chan struct{})
	conn := c.conn
	go func() {
		defer close(sent)
		var line bytes.Buffer
		for _, q := range requests {
			line.WriteString(q.line)
			line.WriteByte('\n')
			line.Write(q.payload)
			// Small requests go out together.
			if line.Len() < 16<<10 {
				continue
			}
			c.deadlineArm()
			if _, err := conn.Write(line.Bytes()); err != nil {
				return // the read of the answer fails too
			}
			line.Reset()
		}
		c.deadlineArm()
		_, _ = conn.Write(line.Bytes()) //nolint:errcheck
	}()
	for i, q := range requests {
		c.deadlineArm()
		if err := done(i, q.answer()); err != nil {
			_ = conn.Close() //nolint:errcheck // ends the write
			<-sent
			return err
		}
	}
	<-sent
	return nil
}

// putRequest makes the request that copies a local file.
func (c *Client) putRequest(localPath, remotePath string) (*batchRequest, error) {
	f, err := os.Open(localPath) //nolint:gosec // path supplied by local caller
	if err != nil {
		return nil, &LocalError{err}
	}
	defer f.Close() //nolint:errcheck
	info, err := f.Stat()
	if err != nil {
		return nil, &LocalError{err}
	}
	payload, err := io.ReadAll(io.LimitReader(f, batchFileSize+1))
	if err != nil {
		return nil, &LocalError{err}
	}
	size := int64(len(payload))
	if size > batchFileSize {
		return nil, errOutgrown
	}
	line := fmt.Sprintf("%s %o %d %s", RolePut, info.Mode().Perm(), size, remotePath)
	return &batchRequest{line: line, payload: payload, answer: func() error {
		_, err := ReadAck(c.reader)
		if err == nil {
			c.copied.Add(size)
		}
		return err
	}}, wireLineCheck(remotePath)
}

func (c *Client) mkdirRequest(remotePath string) (*batchRequest, error) {
	return &batchRequest{line: RoleMkdir + " " + remotePath, answer: func() error {
		_, err := ReadAck(c.reader)
		return err
	}}, wireLineCheck(remotePath)
}

func (c *Client) getRequest(remotePath, localPath string) (*batchRequest, error) {
	return &batchRequest{line: RoleGet + " " + remotePath, answer: func() error {
		hdr, err := c.headerRead()
		if err != nil {
			return err
		}
		refused, err := fileReceive(localPath, hdr.Mode, hdr.Size, c.reader, c.copyPayload)
		if err != nil {
			return fmt.Errorf("dmsgscp: read payload: %w", err)
		}
		if refused != nil {
			return &LocalError{refused}
		}
		return nil
	}}, wireLineCheck(remotePath)
}

// headerRead reads the C-record of a file. A host that cannot serve the path
// answers with a fatal line instead, such as for a missing file.
func (c *Client) headerRead() (Header, error) {
	if b, err := c.reader.Peek(1); err == nil && (b[0] == FatalPrefix || b[0] == WarnPrefix) {
		if _, err := ReadAck(c.reader); err != nil {
			return Header{}, err
		}
	}
	hdr, err := ReadHeader(c.reader)
	if err != nil {
		return hdr, fmt.Errorf("dmsgscp: read header: %w", err)
	}
	if hdr.Type == RecordDirStart || hdr.Type == RecordDirEnd {
		return hdr, ErrDirNotSupported
	}
	if hdr.Type != RecordFile {
		return hdr, fmt.Errorf("dmsgscp: unexpected record type %c", hdr.Type)
	}
	return hdr, nil
}

// wireLineCheck refuses a path that would end its line and start a request of
// its own.
func wireLineCheck(p string) error {
	if strings.ContainsAny(p, "\x00\n\r") {
		return &LocalError{fmt.Errorf("%q: %w", p, ErrInvalidName)}
	}
	return nil
}
