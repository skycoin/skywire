// Package xfer pkg/skychat/xfer/limit.go c3-app-chat
package xfer

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// tooLargePrefix starts the decline reason of a file over the receiver's
// size limit. The limit in bytes follows, so the sender can name it.
const tooLargePrefix = "too large for the recipient: limit "

// StorageFullReason declines a file because the receiver's received files
// already fill its total cap.
const StorageFullReason = "recipient storage full"

var (
	// ErrTooLarge matches a RefusedError for a file over the receiver's limit.
	ErrTooLarge = errors.New("xfer: too large for the recipient")
	// ErrStorageFull matches a RefusedError for a receiver at its total cap.
	ErrStorageFull = errors.New("xfer: recipient storage full")
)

// TooLargeReason is the decline reason for a file over limit bytes.
func TooLargeReason(limit int64) string {
	return tooLargePrefix + strconv.FormatInt(limit, 10) + " bytes"
}

// TooLargeLimit returns the limit a TooLargeReason names.
func TooLargeLimit(reason string) (int64, bool) {
	rest, ok := strings.CutPrefix(reason, tooLargePrefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSuffix(rest, " bytes"), 10, 64)
	return n, err == nil && n > 0
}

// RefusedError is a transfer the receiver declined before any data moved.
type RefusedError struct {
	Reason string
}

func (e *RefusedError) Error() string { return "xfer: transfer declined: " + e.Reason }

// Is matches errDeclined always, and ErrTooLarge or ErrStorageFull by reason.
func (e *RefusedError) Is(target error) bool {
	switch target {
	case errDeclined:
		return true
	case ErrTooLarge:
		_, ok := TooLargeLimit(e.Reason)
		return ok
	case ErrStorageFull:
		return e.Reason == StorageFullReason
	}
	return false
}

// Refuse, returned by an AcceptFunc with ok false, declines with reason.
func Refuse(reason string) io.WriteCloser { return refusal{reason: reason} }

type refusal struct{ reason string }

func (refusal) Write([]byte) (int, error) {
	return 0, errors.New("xfer: a refused transfer has no body")
}
func (refusal) Close() error { return nil }

// Aborter is a destination that discards what it holds when the transfer
// fails, so a file cut off part way does not stay on disk.
type Aborter interface {
	Abort() error
}

// closeFailed ends dst after a failed transfer.
func closeFailed(dst io.WriteCloser) {
	if a, ok := dst.(Aborter); ok {
		_ = a.Abort() //nolint:errcheck
		return
	}
	_ = dst.Close() //nolint:errcheck
}

// cappedWriter fails a write that would take it past max bytes. It guards
// the receiver's disk whatever the sender claims or sends.
type cappedWriter struct {
	w    io.Writer
	max  int64
	done int64
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.done+int64(len(p)) > c.max {
		return 0, fmt.Errorf("%w: more than %d bytes", ErrTooLarge, c.max)
	}
	n, err := c.w.Write(p)
	c.done += int64(n)
	return n, err
}
