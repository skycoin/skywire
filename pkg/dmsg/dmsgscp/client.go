// Package dmsgscp pkg/dmsg/dmsgscp/client.go c3-net-dmsg
//
// scp over dmsg, client side. Hosts before 1.3.139 close the stream after one transfer, and
// Tree handles both kinds.
package dmsgscp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

var errClientClosed = errors.New("dmsgscp: client closed")

// Client is a dmsgscp client over any net.Conn, such as dmsg or skynet. Build one with Dial
// or NewClient.
type Client struct {
	conn   net.Conn
	reader *bufio.Reader
	remote cipher.PubKey
	// idle is the no-progress deadline of the payload copy, not a limit on total duration. It
	// defaults to DefaultIdleTimeout.
	idle time.Duration
	// copied counts over all transfers, size is of the running one.
	copied *atomic.Int64
	size   atomic.Int64
}

// SetIdleTimeout overrides the payload copy's no-progress deadline. A value
// <= 0 is ignored (the default stands). Call before Upload/Download.
func (c *Client) SetIdleTimeout(d time.Duration) {
	if d > 0 {
		c.idle = d
	}
}

// Dial opens a dmsg stream to (rPK:port) and returns a Client. The caller must Close it, as
// Upload and Download do not.
func Dial(ctx context.Context, dmsgC *dmsg.Client, rPK cipher.PubKey, port uint16) (*Client, error) {
	if dmsgC == nil {
		return nil, errors.New("dmsgscp: nil dmsg client")
	}
	addr := dmsg.Addr{PK: rPK, Port: port}
	stream, err := dmsgC.DialStream(ctx, addr)
	if err != nil {
		return nil, fmt.Errorf("dmsgscp: dial %s:%d: %w", rPK, port, err)
	}
	return NewClient(stream, rPK), nil
}

// NewClient wraps an already dialed net.Conn, such as a skynet stream. remote is used only in
// error messages.
func NewClient(conn net.Conn, remote cipher.PubKey) *Client {
	return &Client{
		conn:   conn,
		reader: bufio.NewReader(conn),
		remote: remote,
		idle:   DefaultIdleTimeout,
		copied: new(atomic.Int64),
	}
}

// CloseOnDone closes the stream when ctx ends, which makes a running Upload
// or Download fail. The returned func ends the watch, as context.AfterFunc's.
func (c *Client) CloseOnDone(ctx context.Context) (stop func() bool) {
	conn := c.conn
	return context.AfterFunc(ctx, func() { _ = conn.Close() }) //nolint:errcheck
}

// Close releases the underlying stream.
func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	return err
}

// Download copies remotePath to localPath, or into it when that is a folder. Existing files
// are overwritten.
func (c *Client) Download(remotePath, localPath string) error {
	if c.conn == nil {
		return errClientClosed
	}
	localPath = DownloadPath(remotePath, localPath)

	// Step 1: send role line.
	if err := c.roleWrite(RoleSource, remotePath); err != nil {
		return err
	}

	// Step 2: read the C-record from the host.
	hdr, err := c.headerRead()
	if err != nil {
		return err
	}

	// Open the destination and ack. The wire mode is masked to 0700, as in the host's SINK path.
	mode := hdr.Mode & 0700
	if mode == 0 {
		mode = 0600
	}
	// Ensure the parent directory exists so callers can drop into
	// an arbitrary path without pre-creating.
	if dir := filepath.Dir(localPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return c.fileRefuse(fmt.Errorf("dmsgscp: mkdir parent: %w", err))
		}
	}
	f, err := partialFileCreate(localPath, mode)
	if err != nil {
		return c.fileRefuse(fmt.Errorf("dmsgscp: open local file: %w", err))
	}

	defer f.Discard()

	if err := WriteAck(c.conn); err != nil {
		return fmt.Errorf("dmsgscp: ack header: %w", err)
	}

	// Step 4: read exactly Size bytes.
	if _, err := c.copyPayload(f, c.reader, hdr.Size); err != nil {
		return fmt.Errorf("dmsgscp: read payload: %w", err)
	}

	// Step 5: read the host's trailing ack on the payload.
	if msg, err := ReadAck(c.reader); err != nil {
		if len(msg) > 0 {
			return fmt.Errorf("dmsgscp: peer error: %s: %w", msg, err)
		}
		return fmt.Errorf("dmsgscp: read trailing ack: %w", err)
	}

	if err := f.Commit(); err != nil {
		return c.fileRefuse(fmt.Errorf("dmsgscp: save local file: %w", err))
	}

	// Step 6: send our final ack.
	if err := WriteAck(c.conn); err != nil {
		return fmt.Errorf("dmsgscp: final ack: %w", err)
	}

	return nil
}

// fileRefuse tells the host, which waits for the ack of its header, that the
// file cannot be written.
func (c *Client) fileRefuse(err error) error {
	if werr := WriteFatal(c.conn, err.Error()); werr != nil {
		return werr
	}
	return &LocalError{err}
}

// DownloadPath is where Download writes: localPath, or the file's own name in
// it when it is a folder.
func DownloadPath(remotePath, localPath string) string {
	info, err := os.Stat(localPath)
	if err == nil && info.IsDir() || err != nil && folderNamed(filepath.ToSlash(localPath)) {
		return filepath.Join(localPath, path.Base(remotePath))
	}
	return localPath
}

// UploadPath is remotePath, or the file's own name in it when it can only name
// a folder: it is empty, a dot or ends with a slash.
func UploadPath(localPath, remotePath string) string {
	if folderNamed(remotePath) {
		return path.Join(remotePath, filepath.Base(localPath))
	}
	return remotePath
}

func folderNamed(p string) bool {
	return p == "" || p == "." || strings.HasSuffix(p, "/") || strings.HasSuffix(p, "/.")
}

// Upload pushes localPath to remotePath, relative to the host's rootDir, or into it when that
// is a folder.
func (c *Client) Upload(localPath, remotePath string) error {
	if c.conn == nil {
		return errClientClosed
	}
	remotePath = UploadPath(localPath, remotePath)

	f, err := os.Open(localPath) //nolint:gosec // path supplied by local caller
	if err != nil {
		return &LocalError{fmt.Errorf("dmsgscp: open local file: %w", err)}
	}
	defer f.Close() //nolint:errcheck
	info, err := f.Stat()
	if err != nil {
		return &LocalError{fmt.Errorf("dmsgscp: stat local: %w", err)}
	}
	if info.IsDir() {
		return &LocalError{fmt.Errorf("%s is a folder, use -r to copy it", localPath)}
	}

	// Step 1: send role line.
	if err := c.roleWrite(RoleSink, remotePath); err != nil {
		return err
	}

	// Step 2: wait for the host's ready ack.
	if msg, err := ReadAck(c.reader); err != nil {
		if len(msg) > 0 {
			return fmt.Errorf("dmsgscp: peer error: %s: %w", msg, err)
		}
		return fmt.Errorf("dmsgscp: ready ack: %w", err)
	}

	// Step 3: send C-record. The host uses the name only when the path of
	// the role line is a folder.
	base := filepath.Base(localPath)
	if err := WriteFileHeader(c.conn, info.Mode(), info.Size(), base); err != nil {
		return fmt.Errorf("dmsgscp: write header: %w", err)
	}

	// Step 4: wait for header ack.
	if msg, err := ReadAck(c.reader); err != nil {
		if len(msg) > 0 {
			return fmt.Errorf("dmsgscp: peer error: %s: %w", msg, err)
		}
		return fmt.Errorf("dmsgscp: header ack: %w", err)
	}

	// Step 5: stream the payload.
	if _, err := c.copyPayload(c.conn, f, info.Size()); err != nil {
		return fmt.Errorf("dmsgscp: write payload: %w", err)
	}

	// Step 6: send trailing ack.
	if err := WriteAck(c.conn); err != nil {
		return fmt.Errorf("dmsgscp: write trailing ack: %w", err)
	}

	// Step 7: wait for the host's final ack.
	if msg, err := ReadAck(c.reader); err != nil {
		if len(msg) > 0 {
			return fmt.Errorf("dmsgscp: peer error: %s: %w", msg, err)
		}
		return fmt.Errorf("dmsgscp: final ack: %w", err)
	}

	return nil
}

// Progress returns the payload bytes copied so far and the file size. The size
// is 0 until the payload starts.
func (c *Client) Progress() (copied, size int64) {
	return c.copied.Load(), c.size.Load()
}

func (c *Client) copyPayload(dst io.Writer, src io.Reader, size int64) (int64, error) {
	c.size.Store(size)
	return copyNIdle(copiedCounter{dst, c.copied}, src, size, c.conn, c.idle)
}

// copiedCounter adds the bytes written to w to n.
type copiedCounter struct {
	w io.Writer
	n *atomic.Int64
}

func (c copiedCounter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(int64(n))
	return n, err
}
