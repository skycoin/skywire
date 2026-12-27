// Package xfer pkg/skychat/xfer/xfer.go c3-app-chat
//
// File transfer over one skywire stream: Offer, Accept, Size raw bytes, sha256 Trailer,
// Receipt. The trailer lets the sender stream non-seekable sources in one pass.
package xfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// Offer describes a file being sent. It is the first frame on a transfer stream
// and doubles as the metadata rendered as a message in the conversation.
type Offer struct {
	ID    string        `json:"id"`              // unique per transfer
	Name  string        `json:"name"`            // suggested basename (no path)
	Size  int64         `json:"size"`            // byte count
	MIME  string        `json:"mime,omitempty"`  // best-effort content type
	From  cipher.PubKey `json:"from"`            // sender PK
	Group string        `json:"group,omitempty"` // group id when shared to a group (else 1:1)
}

// acceptMsg is the receiver's accept/decline verdict, sent before the body so a
// declined transfer costs nothing but the offer round-trip.
type acceptMsg struct {
	OK  bool   `json:"ok"`
	Err string `json:"err,omitempty"`
}

// trailer carries the digest the sender computed over the streamed bytes.
type trailer struct {
	SHA256 string `json:"sha256"`
}

// Receipt is the receiver's verdict, returned to the sender at the end.
type Receipt struct {
	ID  string `json:"id"`
	OK  bool   `json:"ok"`
	Err string `json:"err,omitempty"`
}

// DialFunc opens a transfer stream to peer:port over dmsg or skynet, always on
// skyenv.SkychatFilePort, with the same contract as voice.DialFunc.
type DialFunc func(ctx context.Context, peer cipher.PubKey, port uint16) (net.Conn, error)

// AcceptFunc decides an inbound transfer and returns where to stream it. ok=false declines,
// and the sender gets a Receipt with OK=false.
type AcceptFunc func(from cipher.PubKey, offer Offer) (dst io.WriteCloser, ok bool)

// HeldReason is the decline of a receiver that kept a reference to the file
// and will ask for the bytes when it wants them, so for the sender it is sent.
const HeldReason = "held"

// Held, returned by an AcceptFunc with ok false, declines with HeldReason.
var Held io.WriteCloser = held{}

type held struct{}

func (held) Write([]byte) (int, error) { return 0, errors.New("xfer: a held transfer has no body") }
func (held) Close() error              { return nil }

// MaxOfferSize caps a control frame. The data is bounded by offer.Size and by the limit in
// ReceiveLimited.
const MaxOfferSize = message.MaxFrameSize

const (
	// IdleWindow is how long a transfer may make no progress. It is not a total timeout, which
	// would limit file size.
	IdleWindow = 60 * time.Second

	// drainWindow is how long the receiver waits for the sender to hang up after its last
	// frame, see waitPeerClose.
	drainWindow = 2 * time.Second

	// copyChunk is the body copy's granularity — every chunk re-arms the idle
	// deadline and re-checks ctx.
	copyChunk = 32 << 10
)

var (
	errDeclined = errors.New("xfer: transfer declined")

	// ErrNoReceipt means body and digest were fully sent but no verdict came back, so treat it
	// as delivered but unconfirmed, not failed.
	ErrNoReceipt = errors.New("xfer: no receipt")
	// ErrUnreachable is a send whose dial to the peer failed, so nothing went out.
	ErrUnreachable = errors.New("xfer: peer unreachable")
)

// idleConn resets the deadline before every read and write, so only stalling ends a
// transfer. Conns without deadlines ignore it.
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.idle)) //nolint:errcheck
	return c.Conn.Read(p)
}

func (c idleConn) Write(p []byte) (int, error) {
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.idle)) //nolint:errcheck
	return c.Conn.Write(p)
}

// progressConn wraps conn so each I/O gets a fresh idle deadline. Any deadline
// already on the conn from a caller is superseded.
func progressConn(conn net.Conn) net.Conn {
	if conn == nil {
		return nil
	}
	return idleConn{Conn: conn, idle: IdleWindow}
}

// copyN copies exactly n bytes, checking ctx between chunks, and returns the count copied.
func copyN(ctx context.Context, dst io.Writer, src io.Reader, n int64) (int64, error) {
	buf := make([]byte, copyChunk)
	var done int64
	for done < n {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		want := min(n-done, int64(len(buf)))
		rn, rerr := io.ReadFull(src, buf[:want])
		if rn > 0 {
			wn, werr := dst.Write(buf[:rn])
			done += int64(wn)
			if werr != nil {
				return done, werr
			}
			if wn != rn {
				return done, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if rerr == io.ErrUnexpectedEOF {
				rerr = io.EOF // a short source reads as a truncated stream
			}
			return done, rerr
		}
	}
	return done, nil
}

// waitPeerClose waits for the peer to hang up, up to window. The receiver must not close
// first, or a skywire route group may give the sender EOF instead of the receipt.
func waitPeerClose(conn net.Conn, window time.Duration) {
	if conn == nil {
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(window)) //nolint:errcheck
	var b [1]byte
	_, _ = conn.Read(b[:]) //nolint:errcheck // EOF is the expected outcome
}

// Send streams offer and offer.Size bytes of r over conn, then reads the Receipt. r need
// not be seekable, and the caller owns and closes conn.
func Send(ctx context.Context, conn net.Conn, offer Offer, r io.Reader) (Receipt, error) {
	conn = progressConn(conn)

	hdr, err := json.Marshal(offer)
	if err != nil {
		return Receipt{}, fmt.Errorf("xfer: marshal offer: %w", err)
	}
	if err := message.WriteFrame(conn, hdr); err != nil {
		return Receipt{}, fmt.Errorf("xfer: write offer: %w", err)
	}

	// Wait for the receiver's accept/decline before streaming a single byte.
	af, err := message.ReadFrame(conn)
	if err != nil {
		return Receipt{}, fmt.Errorf("xfer: read accept: %w", err)
	}
	var am acceptMsg
	if err := json.Unmarshal(af, &am); err != nil {
		return Receipt{}, fmt.Errorf("xfer: decode accept: %w", err)
	}
	if !am.OK {
		// Declined before the body — a normal outcome, not a transport error.
		return Receipt{ID: offer.ID, OK: false, Err: declineReason(am.Err)}, nil
	}

	h := sha256.New()
	if offer.Size > 0 {
		// Copy to the wire and the hash in one pass.
		n, cerr := copyN(ctx, io.MultiWriter(conn, h), r, offer.Size)
		if cerr != nil {
			return Receipt{}, fmt.Errorf("xfer: stream body (%d/%d bytes): %w", n, offer.Size, cerr)
		}
	}

	tr, err := json.Marshal(trailer{SHA256: hex.EncodeToString(h.Sum(nil))})
	if err != nil {
		return Receipt{}, fmt.Errorf("xfer: marshal trailer: %w", err)
	}
	if err := message.WriteFrame(conn, tr); err != nil {
		return Receipt{}, fmt.Errorf("xfer: write trailer: %w", err)
	}

	rf, err := message.ReadFrame(conn)
	if err != nil {
		// Only the verdict is missing, so report ErrNoReceipt rather than a failed transfer.
		return Receipt{ID: offer.ID}, fmt.Errorf("%w (read: %v)", ErrNoReceipt, err)
	}
	var rc Receipt
	if err := json.Unmarshal(rf, &rc); err != nil {
		return Receipt{}, fmt.Errorf("xfer: decode receipt: %w", err)
	}
	return rc, nil
}

// Receive reads an Offer, asks accept, streams and verifies the body and returns a Receipt.
// It returns errDeclined if refused, and does not close conn.
func Receive(ctx context.Context, from cipher.PubKey, conn net.Conn, accept AcceptFunc) (Offer, error) {
	return ReceiveLimited(ctx, from, conn, accept, 0)
}

// ReceiveLimited is Receive with a size limit, checked after accept and on every write, so
// an understated size is still cut off. Zero means no limit.
func ReceiveLimited(ctx context.Context, from cipher.PubKey, conn net.Conn, accept AcceptFunc, limit int64) (Offer, error) {
	raw := conn
	conn = progressConn(conn)

	of, err := message.ReadFrame(conn)
	if err != nil {
		return Offer{}, fmt.Errorf("xfer: read offer: %w", err)
	}
	var offer Offer
	if err := json.Unmarshal(of, &offer); err != nil {
		return Offer{}, fmt.Errorf("xfer: decode offer: %w", err)
	}
	if offer.Size < 0 {
		_ = sendAccept(conn, false, "negative size") //nolint:errcheck
		return offer, fmt.Errorf("xfer: negative offer size %d", offer.Size)
	}

	dst, ok := accept(from, offer)
	if ok && limit > 0 && offer.Size > limit {
		closeFailed(dst)
		dst, ok = Refuse(TooLargeReason(limit)), false
	}
	if !ok {
		reason := "declined"
		switch d := dst.(type) {
		case held:
			reason = HeldReason
		case refusal:
			reason = d.reason
		}
		if err := sendAccept(conn, false, reason); err == nil {
			// The sender hangs up once it has read the decline. Closing first
			// can cost it the reason, a held file then reads as a failed send.
			waitPeerClose(raw, drainWindow)
		}
		if reason == "declined" || reason == HeldReason {
			return offer, errDeclined
		}
		return offer, &RefusedError{Reason: reason}
	}
	if err := sendAccept(conn, true, ""); err != nil {
		closeFailed(dst)
		return offer, fmt.Errorf("xfer: send accept: %w", err)
	}

	var body io.Writer = dst
	if limit > 0 {
		body = &cappedWriter{w: dst, max: limit}
	}
	h := sha256.New()
	if cerr := streamBody(ctx, conn, body, h, offer.Size); cerr != nil {
		closeFailed(dst)
		_ = sendReceipt(conn, offer.ID, false, cerr.Error()) //nolint:errcheck
		return offer, cerr
	}
	tf, err := message.ReadFrame(conn)
	if err != nil {
		closeFailed(dst)
		_ = sendReceipt(conn, offer.ID, false, "no trailer") //nolint:errcheck
		return offer, fmt.Errorf("xfer: read trailer: %w", err)
	}
	var tr trailer
	if err := json.Unmarshal(tf, &tr); err != nil {
		closeFailed(dst)
		_ = sendReceipt(conn, offer.ID, false, "bad trailer") //nolint:errcheck
		return offer, fmt.Errorf("xfer: decode trailer: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != tr.SHA256 {
		closeFailed(dst)
		_ = sendReceipt(conn, offer.ID, false, "checksum mismatch") //nolint:errcheck
		return offer, fmt.Errorf("xfer: checksum mismatch: got %s want %s", got, tr.SHA256)
	}
	if cerr := dst.Close(); cerr != nil {
		_ = sendReceipt(conn, offer.ID, false, cerr.Error()) //nolint:errcheck
		return offer, fmt.Errorf("xfer: close destination: %w", cerr)
	}

	if err := sendReceipt(conn, offer.ID, true, ""); err != nil {
		return offer, fmt.Errorf("xfer: send receipt: %w", err)
	}
	// Let the sender close first or it may lose the receipt (see waitPeerClose). The unwrapped
	// conn is used so the drain window applies, not the idle window.
	waitPeerClose(raw, drainWindow)
	return offer, nil
}

// streamBody copies exactly size bytes from conn into dst (and h), guarding
// against a short stream.
func streamBody(ctx context.Context, conn net.Conn, dst io.Writer, h hash.Hash, size int64) error {
	if size == 0 {
		return nil
	}
	n, err := copyN(ctx, io.MultiWriter(dst, h), conn, size)
	if err != nil {
		return fmt.Errorf("xfer: stream body (%d/%d bytes): %w", n, size, err)
	}
	return nil
}

func sendAccept(conn net.Conn, ok bool, errMsg string) error {
	b, err := json.Marshal(acceptMsg{OK: ok, Err: errMsg})
	if err != nil {
		return err
	}
	return message.WriteFrame(conn, b)
}

func declineReason(s string) string {
	if s == "" {
		return "declined"
	}
	return s
}

func sendReceipt(conn net.Conn, id string, ok bool, errMsg string) error {
	b, err := json.Marshal(Receipt{ID: id, OK: ok, Err: errMsg})
	if err != nil {
		return err
	}
	return message.WriteFrame(conn, b)
}

// IsDeclined reports whether err is the sentinel returned by Receive when the
// AcceptFunc declined the transfer (so callers can treat it as non-fatal).
func IsDeclined(err error) bool { return errors.Is(err, errDeclined) }

// IsNoReceipt reports whether err means fully delivered with verdict unknown. Treat it as
// sent, not failed.
func IsNoReceipt(err error) bool { return errors.Is(err, ErrNoReceipt) }
