// Package pty pkg/pty/const.go c3-vis-pty
package pty

// Constants related to pty.
const (
	PtyRPCName  = "pty"
	PtyURI      = "dmsgpty/pty"
	PtyProxyURI = "dmsgpty/proxy"
)

// VisorRPCMagic starts a pty proxy connection on the visor RPC port, where
// the visor's cmux routes it to the dmsgpty host instead of net/rpc.
const VisorRPCMagic = "SKYPTY"

const (
	// DefaultCLINet for windows
	DefaultCLINet = "unix"
)

// Constants related to dmsg.
const (
	DefaultPort     = uint16(22)
	DefaultCmd      = "/bin/bash"
	DefaultFlagExec = "-c"
)

// Constants related to whitelist.
const (
	WhitelistRPCName = "whitelist"
	WhitelistURI     = "dmsgpty/whitelist"
)

// Subsystems share the mux, noise stream and whitelist and are dispatched by URI alone, so a
// new one needs only a new URI and older peers reject it without a protocol version bump.
const (
	// SftpURI is the dispatch key for the sftp subsystem, served by github.com/0magnet/sftp with the
	// same whitelist gating as PtyURI.
	SftpURI = "dmsgpty/sftp"

	// ExecStreamURI is the dispatch key for streaming exec. net/rpc cannot stream, so the raw
	// conn speaks HTTP/1.1, with chunked output, the exit code in a trailer and no cap.
	ExecStreamURI = "dmsgpty/exec-stream"
)
