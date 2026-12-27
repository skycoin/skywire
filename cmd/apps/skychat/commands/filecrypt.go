// Package commands cmd/apps/skychat/commands/filecrypt.go c4-app-chat
//
// Container for a group attachment sealed under a per-file key (see group/filekey.go). Chunked
// AES-GCM keeps it seekable and self-describing. Name and size are not hidden.
package commands

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// sealedFileMagic marks a sealed attachment. A future layout takes SGF2, so this build rejects
// it instead of misparsing it.
var sealedFileMagic = []byte("SGF1")

const (
	// chunkPlainSize is the plaintext bytes per AEAD chunk. A Range request decrypts one chunk, and
	// the 28 byte nonce and tag overhead stays negligible.
	chunkPlainSize = 64 << 10

	// sealedNonceLen / sealedTagLen are AES-GCM's fixed widths.
	sealedNonceLen = 12
	sealedTagLen   = 16

	// chunkWireSize is one full chunk on disk at chunkPlainSize.
	chunkWireSize = sealedNonceLen + chunkPlainSize + sealedTagLen

	// maxSealedIDLen bounds each header id so a corrupt or hostile header cannot make the parser
	// allocate. Group ids are 36 bytes and file ids 16.
	maxSealedIDLen = 64

	// maxSealedNameLen bounds the stored display name.
	maxSealedNameLen = 512
)

// errNotSealed reports that a file has no container framing. Callers serve it as it is and do
// not treat it as an error.
var errNotSealed = errors.New("skychat: not a sealed attachment")

// sealedHeader is the parsed container header.
type sealedHeader struct {
	GroupID   string
	FileID    string
	Name      string // original display name, "" when the sender stored none
	PlainSize int64
	HeaderLen int    // bytes of header, i.e. where chunk 0 starts
	RawHeader []byte // exact header bytes, used as AEAD additional data
}

// buildSealedHeader renders the header for one group attachment.
func buildSealedHeader(groupID, fileID, name string, plainSize int64) ([]byte, error) {
	if len(groupID) > maxSealedIDLen || len(fileID) > maxSealedIDLen {
		return nil, fmt.Errorf("skychat: seal: ids exceed %d bytes", maxSealedIDLen)
	}
	if fileID == "" {
		return nil, fmt.Errorf("skychat: seal: file id required")
	}
	if len(name) > maxSealedNameLen {
		name = name[:maxSealedNameLen]
	}
	if plainSize < 0 {
		return nil, fmt.Errorf("skychat: seal: negative size %d", plainSize)
	}
	out := make([]byte, 0, len(sealedFileMagic)+1+len(groupID)+1+len(fileID)+2+len(name)+8)
	out = append(out, sealedFileMagic...)
	out = append(out, byte(len(groupID))) //nolint:gosec // both ids are length-checked against maxSealedIDLen above
	out = append(out, groupID...)
	out = append(out, byte(len(fileID))) //nolint:gosec // ditto
	out = append(out, fileID...)
	var nl [2]byte
	binary.BigEndian.PutUint16(nl[:], uint16(len(name))) //nolint:gosec // clamped above
	out = append(out, nl[:]...)
	out = append(out, name...)
	var sz [8]byte
	binary.BigEndian.PutUint64(sz[:], uint64(plainSize)) //nolint:gosec // guarded non-negative above
	return append(out, sz[:]...), nil
}

// parseSealedHeader reads the header from r. Returns errNotSealed when the
// magic is absent, which is the ordinary "this is a plaintext file" path.
func parseSealedHeader(r io.Reader) (sealedHeader, error) {
	magic := make([]byte, len(sealedFileMagic))
	if _, err := io.ReadFull(r, magic); err != nil {
		return sealedHeader{}, errNotSealed
	}
	for i := range magic {
		if magic[i] != sealedFileMagic[i] {
			return sealedHeader{}, errNotSealed
		}
	}
	// Everything past the magic is a real parse: a file that claims the
	// format and then fails to hold it is corrupt, not plaintext.
	raw := append([]byte(nil), magic...)
	readStr := func(maxLen int, what string) (string, error) {
		var lb [1]byte
		if _, err := io.ReadFull(r, lb[:]); err != nil {
			return "", fmt.Errorf("skychat: sealed attachment: truncated %s length: %w", what, err)
		}
		n := int(lb[0])
		if n > maxLen {
			return "", fmt.Errorf("skychat: sealed attachment: %s length %d exceeds %d", what, n, maxLen)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", fmt.Errorf("skychat: sealed attachment: truncated %s: %w", what, err)
		}
		raw = append(raw, lb[0])
		raw = append(raw, buf...)
		return string(buf), nil
	}
	gid, err := readStr(maxSealedIDLen, "group id")
	if err != nil {
		return sealedHeader{}, err
	}
	fid, err := readStr(maxSealedIDLen, "file id")
	if err != nil {
		return sealedHeader{}, err
	}
	var nl [2]byte
	if _, err := io.ReadFull(r, nl[:]); err != nil {
		return sealedHeader{}, fmt.Errorf("skychat: sealed attachment: truncated name length: %w", err)
	}
	nameLen := int(binary.BigEndian.Uint16(nl[:]))
	if nameLen > maxSealedNameLen {
		return sealedHeader{}, fmt.Errorf("skychat: sealed attachment: name length %d exceeds %d", nameLen, maxSealedNameLen)
	}
	name := make([]byte, nameLen)
	if _, err := io.ReadFull(r, name); err != nil {
		return sealedHeader{}, fmt.Errorf("skychat: sealed attachment: truncated name: %w", err)
	}
	raw = append(raw, nl[:]...)
	raw = append(raw, name...)

	var sz [8]byte
	if _, err := io.ReadFull(r, sz[:]); err != nil {
		return sealedHeader{}, fmt.Errorf("skychat: sealed attachment: truncated size: %w", err)
	}
	size := binary.BigEndian.Uint64(sz[:])
	if size > 1<<62 {
		return sealedHeader{}, fmt.Errorf("skychat: sealed attachment: implausible size %d", size)
	}
	raw = append(raw, sz[:]...)
	return sealedHeader{
		GroupID:   gid,
		FileID:    fid,
		Name:      string(name),
		PlainSize: int64(size), //nolint:gosec // bounded above
		HeaderLen: len(raw),
		RawHeader: raw,
	}, nil
}

// chunkAAD is the header, chunk index and last-chunk flag, so that reorder, splice, header
// edits and truncation all fail the tag check.
func chunkAAD(header []byte, index uint64, final bool) []byte {
	aad := make([]byte, 0, len(header)+9)
	aad = append(aad, header...)
	var idx [8]byte
	binary.BigEndian.PutUint64(idx[:], index)
	aad = append(aad, idx[:]...)
	if final {
		aad = append(aad, 1)
	} else {
		aad = append(aad, 0)
	}
	return aad
}

// newGCM builds the AEAD for a 32-byte file key.
func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("skychat: attachment key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("skychat: attachment aes: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("skychat: attachment gcm: %w", err)
	}
	return gcm, nil
}

// sealFileTo writes the sealed container for srcPath to dstPath. An empty source still gets one
// empty final chunk, so the end of the file is always authenticated.
func sealFileTo(srcPath, dstPath, groupID, fileID, name string, key []byte) error {
	gcm, err := newGCM(key)
	if err != nil {
		return err
	}
	src, err := os.Open(srcPath) //nolint:gosec // caller-supplied local source
	if err != nil {
		return fmt.Errorf("skychat: seal: open source: %w", err)
	}
	defer func() { _ = src.Close() }() //nolint:errcheck
	fi, err := src.Stat()
	if err != nil {
		return fmt.Errorf("skychat: seal: stat source: %w", err)
	}
	header, err := buildSealedHeader(groupID, fileID, name, fi.Size())
	if err != nil {
		return err
	}
	dst, err := os.Create(dstPath) //nolint:gosec // dst rooted in downloadsDir by callers
	if err != nil {
		return fmt.Errorf("skychat: seal: create destination: %w", err)
	}
	if err := sealStream(src, dst, header, gcm); err != nil {
		_ = dst.Close()        //nolint:errcheck
		_ = os.Remove(dstPath) //nolint:errcheck // never leave a half-sealed file behind
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(dstPath) //nolint:errcheck
		return fmt.Errorf("skychat: seal: close destination: %w", err)
	}
	return nil
}

// sealStream is sealFileTo's body, split out so tests can drive it without
// touching disk.
func sealStream(src io.Reader, dst io.Writer, header []byte, gcm cipher.AEAD) error {
	if _, err := dst.Write(header); err != nil {
		return fmt.Errorf("skychat: seal: write header: %w", err)
	}
	buf := make([]byte, chunkPlainSize)
	nonce := make([]byte, sealedNonceLen)
	var index uint64
	for {
		n, rErr := io.ReadFull(src, buf)
		// A short read means this is the tail: seal what we have as the
		// final chunk. Anything else is a real read failure.
		final := rErr == io.EOF || rErr == io.ErrUnexpectedEOF
		if rErr != nil && !final {
			return fmt.Errorf("skychat: seal: read source: %w", rErr)
		}
		if _, err := rand.Read(nonce); err != nil {
			return fmt.Errorf("skychat: seal: nonce: %w", err)
		}
		out := make([]byte, sealedNonceLen, sealedNonceLen+n+sealedTagLen)
		copy(out, nonce)
		out = gcm.Seal(out, nonce, buf[:n], chunkAAD(header, index, final))
		if _, err := dst.Write(out); err != nil {
			return fmt.Errorf("skychat: seal: write chunk: %w", err)
		}
		if final {
			return nil
		}
		index++
	}
}

// sealedFileReader is a seekable io.ReadSeeker over the plaintext, so http.ServeContent can
// serve ranges. It is not safe for concurrent use.
type sealedFileReader struct {
	f      *os.File
	gcm    cipher.AEAD
	hdr    sealedHeader
	pos    int64 // plaintext offset
	chunk  []byte
	chunkI int64 // which chunk `chunk` holds; -1 when empty
}

// openSealedFile returns a plaintext view of path, trying each key with the current epoch
// first. It returns errNotSealed for a plaintext file.
func openSealedFile(path string, keys [][]byte) (*sealedFileReader, error) {
	f, err := os.Open(path) //nolint:gosec // callers pass a sanitized downloads-dir path
	if err != nil {
		return nil, err
	}
	hdr, err := parseSealedHeader(f)
	if err != nil {
		_ = f.Close() //nolint:errcheck
		return nil, err
	}
	// AES-GCM authenticates, so a wrong key fails the tag instead of yielding garbage.
	for _, k := range keys {
		gcm, gErr := newGCM(k)
		if gErr != nil {
			continue
		}
		r := &sealedFileReader{f: f, gcm: gcm, hdr: hdr, chunkI: -1}
		if _, rErr := r.loadChunk(0); rErr != nil {
			continue
		}
		// Check the last chunk up front. An exactly aligned file's final chunk is empty, so nothing
		// would otherwise read it and a truncated file would look complete.
		if last := r.chunkCount() - 1; last > 0 {
			if _, rErr := r.loadChunk(last); rErr != nil {
				continue
			}
			// Restore the front-of-file cache the first Read will want.
			if _, rErr := r.loadChunk(0); rErr != nil {
				continue
			}
		}
		return r, nil
	}
	_ = f.Close() //nolint:errcheck
	return nil, fmt.Errorf("skychat: sealed attachment %s: no group key opens it or it is incomplete", path)
}

// chunkCount is how many chunks the container holds. The +1 matters, because an exactly aligned
// file ends with an empty final chunk that changes the AAD.
func (r *sealedFileReader) chunkCount() int64 {
	return r.hdr.PlainSize/chunkPlainSize + 1
}

// loadChunk decrypts chunk i into r.chunk.
func (r *sealedFileReader) loadChunk(i int64) ([]byte, error) {
	if r.chunkI == i && r.chunk != nil {
		return r.chunk, nil
	}
	count := r.chunkCount()
	if i < 0 || i >= count {
		return nil, io.EOF
	}
	final := i == count-1
	plainLen := int64(chunkPlainSize)
	if final {
		plainLen = max(r.hdr.PlainSize-i*chunkPlainSize, 0)
	}
	wire := make([]byte, sealedNonceLen+plainLen+sealedTagLen)
	off := int64(r.hdr.HeaderLen) + i*chunkWireSize
	if _, err := r.f.ReadAt(wire, off); err != nil {
		return nil, fmt.Errorf("skychat: sealed attachment: read chunk %d: %w", i, err)
	}
	pt, err := r.gcm.Open(nil, wire[:sealedNonceLen], wire[sealedNonceLen:], chunkAAD(r.hdr.RawHeader, uint64(i), final)) //nolint:gosec // i >= 0 checked above
	if err != nil {
		return nil, fmt.Errorf("skychat: sealed attachment: chunk %d failed authentication: %w", i, err)
	}
	r.chunk, r.chunkI = pt, i
	return pt, nil
}

// Read implements io.Reader over the plaintext.
func (r *sealedFileReader) Read(p []byte) (int, error) {
	if r.pos >= r.hdr.PlainSize {
		return 0, io.EOF
	}
	i := r.pos / chunkPlainSize
	chunk, err := r.loadChunk(i)
	if err != nil {
		return 0, err
	}
	within := r.pos - i*chunkPlainSize
	if within >= int64(len(chunk)) {
		return 0, io.EOF
	}
	n := copy(p, chunk[within:])
	r.pos += int64(n)
	return n, nil
}

// Seek implements io.Seeker over the plaintext. Seeking past the end is
// allowed (matching *os.File) and simply reads zero bytes.
func (r *sealedFileReader) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.hdr.PlainSize + offset
	default:
		return 0, fmt.Errorf("skychat: sealed attachment: invalid whence %d", whence)
	}
	if abs < 0 {
		return 0, errors.New("skychat: sealed attachment: negative seek")
	}
	r.pos = abs
	return abs, nil
}

// Size is the plaintext length, for Content-Length / ServeContent.
func (r *sealedFileReader) Size() int64 { return r.hdr.PlainSize }

// Header returns the parsed header with the group, file and display name, so a file found on
// disk needs no other lookup.
func (r *sealedFileReader) Header() sealedHeader { return r.hdr }

// Close releases the underlying file.
func (r *sealedFileReader) Close() error { return r.f.Close() }

// sealedFileHeader peeks at a file's header without decrypting anything.
// Returns errNotSealed for a plaintext file.
func sealedFileHeader(path string) (sealedHeader, error) {
	f, err := os.Open(path) //nolint:gosec // callers pass a sanitized downloads-dir path
	if err != nil {
		return sealedHeader{}, err
	}
	defer func() { _ = f.Close() }() //nolint:errcheck
	return parseSealedHeader(f)
}
