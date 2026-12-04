// Package skynet pkg/skynet/common.go c2-app-skynet
package skynet

import (
	"encoding/json"
	"io"
)

// MaxRequestSize limits incoming request bodies to prevent memory exhaustion.
const MaxRequestSize = 10 * 1024 * 1024 // 10 MB

// ClientMsg is the initial JSON request from client to server. Exported so
// in-process consumers (e.g. pkg/skynetweb) can speak the same protocol
// without redefining the wire format.
type ClientMsg struct {
	Port int `json:"port"`
	// PK names a service the visor hosts under its own key. Empty means the
	// visor itself.
	PK string `json:"pk,omitempty"`
}

// ServerReply is the server's JSON response to ClientMsg.
type ServerReply struct {
	Error *string `json:"error,omitempty"`
	// PK echoes ClientMsg.PK once the stream is handed to that service.
	PK string `json:"pk,omitempty"`
	// Sig is the service key's signature naming this visor as its host, see
	// SignHosted. A caller checks it against the key its stream reached.
	Sig string `json:"sig,omitempty"`
}

// Exported aliases keep the existing internal call sites working.
// The lower-case types used to be private; changing them to aliases
// preserves every field access without touching server.go / client.go
// callers and lets pkg/skynetweb import the canonical shape.
type (
	clientMsg   = ClientMsg
	serverReply = ServerReply
)

// ServerReplyRead reads one ServerReply off r and nothing past it. The
// forwarded service can speak first (an sshd or SMTP banner), so its bytes
// may already follow the reply on the stream and must be left for the caller.
func ServerReplyRead(r io.Reader) (ServerReply, error) {
	var reply ServerReply
	err := json.NewDecoder(byteReader{r}).Decode(&reply)
	return reply, err
}

// byteReader hands the decoder one byte per Read. A JSON object ends at its
// closing brace, so the decoder stops there without reading ahead.
type byteReader struct{ r io.Reader }

func (b byteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return b.r.Read(p[:1])
}
