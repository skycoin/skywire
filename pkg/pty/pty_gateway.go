// Package pty pkg/pty/pty_gateway.go c3-vis-pty
package pty

import (
	"fmt"
)

// WinSize wraps around pty.Winsize and *windows.Coord
type WinSize struct {
	X    uint16
	Y    uint16
	Rows uint16
	Cols uint16
}

// PtyGateway represents a pty gateway, hosted by the pty.SessionServer.
//
// Exec is the non-interactive variant of Start: one command, capture
// stdout/stderr/exit-code, return. Uses the same whitelist as Start
// — a host that trusts a PK to spawn a shell implicitly trusts it
// to run one command (strictly less powerful surface). See
// exec_gateway.go for the impl + caps.
type PtyGateway interface {
	Start(req *CommandReq, _ *struct{}) error
	Stop(_, _ *struct{}) error
	Read(reqN *int, respB *[]byte) error
	Write(reqB *[]byte, respN *int) error
	SetPtySize(size *WinSize, _ *struct{}) error
	Exec(req *CommandExecReq, resp *CommandExecResult) error
	// Ping is a no-op round-trip used as a dmsg-stream keepalive for the
	// interactive terminal — its response read refreshes the stream's
	// idle read deadline. See pkg/pty/ui.go's keepalive goroutine.
	Ping(_, _ *struct{}) error
}

// CommandReq represents a pty command.
type CommandReq struct {
	Name string
	Arg  []string
	Size *WinSize
	Env  []string // Environment variables to pass to the PTY (e.g., TERM=xterm-256color)
}

// LocalPtyGateway is the gateway to a local pty.
type LocalPtyGateway struct {
	ses *Pty
	// runAs, when set, is the user Exec runs commands as.
	runAs *runAs
}

// NewPtyGateway creates a new gateway to a local pty.
func NewPtyGateway(ses *Pty) PtyGateway {
	return &LocalPtyGateway{ses: ses}
}

// Stop stops the local pty.
func (g *LocalPtyGateway) Stop(_, _ *struct{}) error {
	return g.ses.Stop()
}

// maxPtyReadSize is the maximum bytes that can be requested in a single PTY read.
const maxPtyReadSize = 64 * 1024 // 64KB

// Read reads from the local pty.
func (g *LocalPtyGateway) Read(reqN *int, respB *[]byte) error {
	n := *reqN
	if n <= 0 {
		return fmt.Errorf("invalid read size: %d", n)
	}
	if n > maxPtyReadSize {
		n = maxPtyReadSize
	}
	b := make([]byte, n)
	nr, err := g.ses.Read(b)
	*respB = b[:nr]
	return err
}

// Start starts the local pty.
func (g *LocalPtyGateway) Start(req *CommandReq, _ *struct{}) error {
	return g.ses.Start(req.Name, req.Arg, req.Size, req.Env)
}

// Write writes to the local pty.
func (g *LocalPtyGateway) Write(wb *[]byte, n *int) error {
	var err error
	*n, err = g.ses.Write(*wb)
	return err
}

// SetPtySize sets the local pty's window size.
func (g *LocalPtyGateway) SetPtySize(size *WinSize, _ *struct{}) error {
	return g.ses.SetPtySize(size)
}

// Ping is a no-op keepalive round-trip. The interactive web terminal
// calls it periodically so an idle pty stream keeps refreshing its
// StreamIdleTimeout read deadline and isn't torn down after 2 minutes of
// inactivity (the dmsg analog of SSH's ServerAliveInterval).
func (g *LocalPtyGateway) Ping(_, _ *struct{}) error {
	return nil
}

// SetPtySize sets the remote pty's window size.
func (g *ProxiedPtyGateway) SetPtySize(size *WinSize, _ *struct{}) error {
	return g.ptyC.SetPtySize(size)
}

// ProxiedPtyGateway is an RPC gateway for a remote pty.
type ProxiedPtyGateway struct {
	ptyC *PtyClient
}

// NewProxyGateway creates a new pty-proxy gateway
func NewProxyGateway(ptyC *PtyClient) PtyGateway {
	return &ProxiedPtyGateway{ptyC: ptyC}
}

// Start starts the remote pty.
func (g *ProxiedPtyGateway) Start(req *CommandReq, _ *struct{}) error {
	return g.ptyC.StartWithSize(req.Name, req.Arg, req.Size, req.Env)
}

// Stop stops the remote pty.
func (g *ProxiedPtyGateway) Stop(_, _ *struct{}) error {
	return g.ptyC.Stop()
}

// Read reads from the remote pty.
func (g *ProxiedPtyGateway) Read(reqN *int, respB *[]byte) error {
	n := *reqN
	if n <= 0 {
		return fmt.Errorf("invalid read size: %d", n)
	}
	if n > maxPtyReadSize {
		n = maxPtyReadSize
	}
	b := make([]byte, n)
	nr, err := g.ptyC.Read(b)
	*respB = b[:nr]
	return err
}

// Write writes to the remote pty.
func (g *ProxiedPtyGateway) Write(reqB *[]byte, respN *int) error {
	var err error
	*respN, err = g.ptyC.Write(*reqB)
	return err
}

// Ping forwards the keepalive round-trip to the remote pty.
func (g *ProxiedPtyGateway) Ping(_, _ *struct{}) error {
	return g.ptyC.Ping()
}
