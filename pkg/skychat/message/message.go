// Package message pkg/skychat/message/message.go c3-app-chat
//
// Length-prefixed frames (4-byte big-endian, max 64 KiB) and the chat envelope, shared by
// native and wasm. Unframed peers cannot talk to framed ones.
package message

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// MaxFrameSize bounds a single framed payload. A larger frame on read is rejected
// as an out-of-sync or hostile peer (or an old, unframed binary).
const MaxFrameSize = 64 * 1024

var errEmptyPayload = errors.New("skychat: empty payload")

// WriteFrame writes payload as one length-prefixed frame: a 4-byte big-endian
// length followed by exactly that many bytes. Rejects an empty or oversize payload.
func WriteFrame(w io.Writer, payload []byte) error {
	if len(payload) == 0 {
		return errEmptyPayload
	}
	if len(payload) > MaxFrameSize {
		return fmt.Errorf("skychat: payload %d > max %d", len(payload), MaxFrameSize)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload))) //nolint:gosec // len bounded by MaxFrameSize above
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame reads one frame, rejecting zero or oversize lengths, which usually means an
// unframed peer.
func ReadFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(hdr[:])
	if length == 0 {
		return nil, errors.New("skychat: zero-length frame")
	}
	if length > MaxFrameSize {
		return nil, fmt.Errorf("skychat: frame %d > max %d (peer running old unframed protocol?)", length, MaxFrameSize)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// FirstFrameTimeout bounds the wait for the first frame on a fresh inbound
// stream, so a peer that opens one and stays silent cannot hold it.
var FirstFrameTimeout = 30 * time.Second

// ReadFirstFrame reads the first frame of an inbound conn within
// FirstFrameTimeout and clears the deadline again for the rest of the stream.
func ReadFirstFrame(c net.Conn) ([]byte, error) {
	_ = c.SetReadDeadline(time.Now().Add(FirstFrameTimeout)) //nolint:errcheck
	b, err := ReadFrame(c)
	_ = c.SetReadDeadline(time.Time{}) //nolint:errcheck
	return b, err
}

// Conn adds framing and a write mutex, so that concurrent writers cannot interleave frames.
// Reads need a single owner.
type Conn struct {
	net.Conn
	writeMu sync.Mutex
}

// NewConn wraps c with framing.
func NewConn(c net.Conn) *Conn { return &Conn{Conn: c} }

// WriteFrame writes a length-prefixed frame, serialized against other writers.
func (c *Conn) WriteFrame(payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return WriteFrame(c.Conn, payload)
}

// WriteFrameDeadline is WriteFrame with a write deadline, set after the mutex and then
// cleared. timeout <= 0 means no bound.
func (c *Conn) WriteFrameDeadline(payload []byte, timeout time.Duration) error {
	if timeout <= 0 {
		return c.WriteFrame(payload)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// On a SetWriteDeadline error, still try an unbounded write.
	_ = c.Conn.SetWriteDeadline(time.Now().Add(timeout))        //nolint:errcheck,gosec
	defer func() { _ = c.Conn.SetWriteDeadline(time.Time{}) }() //nolint:errcheck,gosec
	return WriteFrame(c.Conn, payload)
}

// ReadFrame reads one length-prefixed frame from the underlying conn.
func (c *Conn) ReadFrame() ([]byte, error) { return ReadFrame(c.Conn) }

// Envelope is the opt-in JSON receipt protocol, chat-msg, chat-ack (received) and chat-read
// (read). A default send is plain text.
type Envelope struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Body string `json:"body,omitempty"`
	Ack  bool   `json:"ack,omitempty"` // chat-msg only: request ack-on-receipt
	// ReplyTo is the ID of the quoted chat-msg. omitempty keeps older peers compatible.
	ReplyTo string `json:"reply_to,omitempty"`
}

// Envelope type values.
const (
	TypeMsg  = "chat-msg"
	TypeAck  = "chat-ack"
	TypeRead = "chat-read"
	// TypeDelete is delete-for-everyone of the message with that id. It is never shown as chat,
	// and older peers ignore it.
	TypeDelete = "chat-delete"
)

// Marshal encodes the envelope as its JSON wire bytes.
func (e Envelope) Marshal() ([]byte, error) { return json.Marshal(e) }

// ParseEnvelope accepts only valid JSON with a known chat-* type, so plain text that looks
// like JSON still arrives as text.
func ParseEnvelope(payload []byte) (env Envelope, ok bool) {
	t := bytes.TrimSpace(payload)
	if len(t) == 0 || t[0] != '{' {
		return Envelope{}, false
	}
	if err := json.Unmarshal(t, &env); err != nil {
		return Envelope{}, false
	}
	switch env.Type {
	case TypeMsg, TypeAck, TypeRead, TypeDelete:
		return env, true
	}
	return Envelope{}, false
}
