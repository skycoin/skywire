// Package dmsgscp pkg/dmsg/dmsgscp/protocol.go c3-net-dmsg
//
// Header parsing and ack helpers for an scp-like protocol. D and E records are rejected, and
// callers must still run paths through ResolveSafePath.
package dmsgscp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// RecordType identifies a parsed protocol record.
type RecordType byte

// Supported record types.
const (
	// RecordFile is a `C` (file) record.
	RecordFile RecordType = 'C'
	// RecordDirStart is a `D` (start-of-directory) record. v1 rejects.
	RecordDirStart RecordType = 'D'
	// RecordDirEnd is an `E` (end-of-directory) record. v1 rejects.
	RecordDirEnd RecordType = 'E'
)

// Header is one parsed protocol record. For RecordDirEnd, only Type
// is meaningful; Mode/Size/Name are zero.
type Header struct {
	Type RecordType
	Mode os.FileMode // permission bits parsed from the octal field
	Size int64       // payload size in bytes (0 for D/E)
	Name string      // basename, validated against traversal
}

// Sentinel parser errors, for use with errors.Is.
var (
	// ErrShortHeader signals a header line shorter than the minimum
	// valid form (`C0 0 x`).
	ErrShortHeader = errors.New("dmsgscp: header too short")
	// ErrHeaderTooLong signals a header line above MaxHeaderLen.
	ErrHeaderTooLong = errors.New("dmsgscp: header line exceeds max length")
	// ErrUnknownRecord signals a leading byte we don't recognize.
	ErrUnknownRecord = errors.New("dmsgscp: unknown record type")
	// ErrBadMode signals an unparseable octal mode field.
	ErrBadMode = errors.New("dmsgscp: bad octal mode")
	// ErrBadSize signals an unparseable or out-of-range size field.
	ErrBadSize = errors.New("dmsgscp: bad size")
	// ErrEmptyName signals a missing or whitespace-only name.
	ErrEmptyName = errors.New("dmsgscp: empty name")
	// ErrNameTooLong signals a name above MaxNameLen.
	ErrNameTooLong = errors.New("dmsgscp: name exceeds max length")
	// ErrPathTraversal signals a name containing `..` or absolute paths.
	ErrPathTraversal = errors.New("dmsgscp: name contains path traversal")
	// ErrInvalidName signals a name with NUL or newline bytes.
	ErrInvalidName = errors.New("dmsgscp: name contains invalid characters")
	// ErrDirNotSupported is returned when a D/E record arrives — v1
	// is files-only.
	ErrDirNotSupported = errors.New("dmsgscp: directory transfer not implemented in v1")
)

// ReadHeader reads one header line. ErrHeaderTooLong should abort the stream, and io.EOF
// means the peer closed cleanly with no more records.
func ReadHeader(r *bufio.Reader) (Header, error) {
	// ReadSlice enforces the cap before a string is allocated.
	line, err := r.ReadSlice('\n')
	if err != nil {
		// Report an overflowing line as our cap error.
		if errors.Is(err, bufio.ErrBufferFull) {
			return Header{}, ErrHeaderTooLong
		}
		// EOF / unexpected EOF / closed pipe propagate verbatim.
		return Header{}, err
	}
	if len(line) > MaxHeaderLen {
		return Header{}, ErrHeaderTooLong
	}
	// Strip trailing \n (and optional \r for robustness against
	// peers that CRLF their wire).
	line = trimTrailingNewline(line)
	if len(line) == 0 {
		return Header{}, ErrShortHeader
	}

	switch RecordType(line[0]) {
	case RecordDirEnd:
		// `E` is the entire line; anything after is malformed.
		if len(line) != 1 {
			return Header{}, ErrUnknownRecord
		}
		return Header{Type: RecordDirEnd}, nil

	case RecordFile, RecordDirStart:
		return parseFileOrDir(RecordType(line[0]), line[1:])

	default:
		return Header{}, fmt.Errorf("%w: %q", ErrUnknownRecord, string(line[0]))
	}
}

// parseFileOrDir parses the body of a C or D record — the part
// AFTER the leading type byte. Format: `<octal-mode> <size> <name>`.
func parseFileOrDir(typ RecordType, body []byte) (Header, error) {
	// SplitN(3) keeps names that contain spaces, which scp allows.
	parts := strings.SplitN(string(body), " ", 3)
	if len(parts) != 3 {
		return Header{}, ErrShortHeader
	}

	// Mode: octal, leading zero by convention. ParseUint handles
	// both "0644" and "644" interchangeably with base 8.
	mode64, err := strconv.ParseUint(parts[0], 8, 32)
	if err != nil {
		return Header{}, fmt.Errorf("%w: %q", ErrBadMode, parts[0])
	}

	// Size: decimal, non-negative.
	size, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return Header{}, fmt.Errorf("%w: %q", ErrBadSize, parts[1])
	}
	if size < 0 {
		return Header{}, fmt.Errorf("%w: negative", ErrBadSize)
	}

	name := parts[2]
	if err := validateName(name); err != nil {
		return Header{}, err
	}

	// `D` records always carry size 0 in real scp — enforce that so
	// a malicious peer can't smuggle a non-zero size field through.
	if typ == RecordDirStart && size != 0 {
		return Header{}, fmt.Errorf("%w: D-record size must be 0", ErrBadSize)
	}

	return Header{
		Type: typ,
		// Drop setuid, setgid and sticky bits from incoming records.
		Mode: os.FileMode(mode64) & os.ModePerm,
		Size: size,
		Name: name,
	}, nil
}

// validateName enforces the path safety rules on a header name and returns a sentinel error.
func validateName(name string) error {
	if name == "" {
		return ErrEmptyName
	}
	if len(name) > MaxNameLen {
		return ErrNameTooLong
	}
	return validatePath(name)
}

// validatePath applies the rules of validateName to a path, where only each
// name in it is limited to MaxNameLen.
func validatePath(name string) error {
	if name == "" {
		return ErrEmptyName
	}
	if len(name) > MaxPathLen {
		return ErrNameTooLong
	}
	for _, p := range strings.Split(name, "/") {
		if len(p) > MaxNameLen {
			return ErrNameTooLong
		}
	}
	// NUL and newline would let a peer add header lines or truncate strings downstream.
	if strings.ContainsAny(name, "\x00\n\r") {
		return ErrInvalidName
	}
	// Reject absolute paths and `..` on every OS, as nothing above rootDir may be named.
	if filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) {
		return ErrPathTraversal
	}
	// Split on both separators so a Windows-style backslash path
	// is caught even when running on Linux.
	for _, sep := range []string{"/", `\`} {
		for _, p := range strings.Split(name, sep) {
			if p == ".." {
				return ErrPathTraversal
			}
		}
	}
	return nil
}

// WriteFileHeader emits a `C<mode> <size> <name>\n` line.
func WriteFileHeader(w io.Writer, mode os.FileMode, size int64, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	if size < 0 {
		return fmt.Errorf("%w: negative", ErrBadSize)
	}
	// Mode is masked to the permission bits — same hardening we
	// apply on the read side.
	line := fmt.Sprintf("C%04o %d %s\n", uint32(mode&os.ModePerm), size, name)
	if len(line) > MaxHeaderLen {
		return ErrHeaderTooLong
	}
	_, err := io.WriteString(w, line)
	return err
}

// WriteAck writes a single ack byte (\x00) to the peer.
func WriteAck(w io.Writer) error {
	_, err := w.Write([]byte{AckByte})
	return err
}

// ReadAck reads one ack byte. A warning line returns its text with nil error, a fatal line an
// error, and an I/O failure (nil, err).
func ReadAck(r *bufio.Reader) ([]byte, error) {
	b, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	switch b {
	case AckByte:
		return nil, nil
	case WarnPrefix, FatalPrefix:
		// Accept a line of any length, as truncating the peer's error would hinder debugging.
		line, lerr := r.ReadBytes('\n')
		// Strip trailing newline for cleaner display.
		line = trimTrailingNewline(line)
		if b == FatalPrefix {
			return line, &FatalError{Msg: string(line)}
		}
		// Warning: not an error, just a message.
		return line, lerr
	default:
		return nil, fmt.Errorf("dmsgscp: unexpected byte 0x%02x from peer", b)
	}
}

// FatalError wraps a fatal message from the peer, so errors.As can extract its text.
type FatalError struct {
	Msg string
}

// Error implements the error interface.
func (e *FatalError) Error() string { return "dmsgscp: peer reported fatal: " + e.Msg }

// WriteFatal writes a fatal-prefix error line to the peer and
// returns any I/O error. Format: \x02<msg>\n.
func WriteFatal(w io.Writer, msg string) error {
	// Replace any newlines in the message — they'd let a malicious
	// caller inject extra framing on the wire.
	clean := strings.ReplaceAll(msg, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	_, err := fmt.Fprintf(w, "%c%s\n", FatalPrefix, clean)
	return err
}

// WriteWarn writes a warning line, \x01<msg>\n, after which the peer may continue.
func WriteWarn(w io.Writer, msg string) error {
	clean := strings.ReplaceAll(msg, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	_, err := fmt.Fprintf(w, "%c%s\n", WarnPrefix, clean)
	return err
}

// ResolveSafePath joins rootDir and name, or returns ErrPathTraversal. The check is purely
// structural, so callers must not run EvalSymlinks on the result before I/O.
func ResolveSafePath(rootDir, name string) (string, error) {
	if err := validatePath(name); err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absRoot, name)
	cleaned := filepath.Clean(joined)
	// The trailing separator stops "/root-evil" passing a "/root" prefix check.
	rootWithSep := absRoot
	if !strings.HasSuffix(rootWithSep, string(filepath.Separator)) {
		rootWithSep += string(filepath.Separator)
	}
	if cleaned != absRoot && !strings.HasPrefix(cleaned, rootWithSep) {
		return "", ErrPathTraversal
	}
	return cleaned, nil
}

// lineRead reads a line of at most MaxLineLen bytes, without its end.
func lineRead(r *bufio.Reader) (string, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > MaxLineLen {
			return "", ErrHeaderTooLong
		}
		line = append(line, part...)
		if err == nil {
			return string(trimTrailingNewline(line)), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return "", err
		}
	}
}

// trimTrailingNewline strips a single trailing \n and an optional
// preceding \r. Returns a slice into the input (no allocation).
func trimTrailingNewline(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] == '\r' {
		b = b[:len(b)-1]
	}
	return b
}
