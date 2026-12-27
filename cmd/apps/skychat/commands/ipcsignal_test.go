// Package commands cmd/apps/skychat/commands/ipcsignal_test.go c4-app-chat
//
// Tests for the IPC shutdown handler. A read error must break the loop, since golang-ipc then
// returns at once forever, so the test asserts exactly one read.
package commands

import (
	"errors"
	"sync"
	"testing"
	"time"

	ipc "github.com/0magnet/golang-ipc"

	"github.com/skycoin/skywire/pkg/skyenv"
)

// fakeIPC is a scripted ipcConn that repeats its last step forever, as golang-ipc does after
// closing the receive channel.
type fakeIPC struct {
	mu     sync.Mutex
	script []ipcStep
	reads  int
	closed int
	// maxReads bounds a runaway loop. Past it Read returns SHUTDOWN, so a build that ignores read
	// errors fails on the read count at once.
	maxReads int
}

type ipcStep struct {
	msg *ipc.Message
	err error
}

func newFakeIPC(script ...ipcStep) *fakeIPC {
	return &fakeIPC{script: script, maxReads: 100}
}

func (f *fakeIPC) Read() (*ipc.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.reads > f.maxReads {
		return msg(skyenv.IPCShutdownMessageType), nil // see maxReads
	}
	idx := f.reads - 1
	if idx >= len(f.script) {
		idx = len(f.script) - 1 // repeat the terminal step, like the real client
	}
	s := f.script[idx]
	return s.msg, s.err
}

func (f *fakeIPC) Close() {
	f.mu.Lock()
	f.closed++
	f.mu.Unlock()
}

func (f *fakeIPC) counts() (reads, closed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads, f.closed
}

// runLoop runs ipcSignalLoop with a watchdog so a spinning regression fails
// loudly instead of blocking the package for the whole test timeout.
func runLoop(t *testing.T, f *fakeIPC) {
	t.Helper()
	if appLog == nil {
		appLog = func(string, ...any) {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ipcSignalLoop(f)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		reads, _ := f.counts()
		t.Fatalf("ipcSignalLoop did not return (%d reads) — the read loop is spinning", reads)
	}
}

func msg(msgType int) *ipc.Message { return &ipc.Message{MsgType: msgType} }

// TestIPCSignalLoop_ReadErrorStopsAfterOneRead is the regression guard for the
// Windows CI outage: a read error must terminate the loop immediately.
func TestIPCSignalLoop_ReadErrorStopsAfterOneRead(t *testing.T) {
	// The real failure mode: Read errors and keeps erroring, because
	// golang-ipc closed the receive channel underneath it.
	f := newFakeIPC(ipcStep{err: errors.New("the received channel has been closed")})
	runLoop(t, f)

	reads, closed := f.counts()
	if reads != 1 {
		t.Errorf("Read called %d times after an error; want exactly 1 "+
			"(more than one means the loop is spinning on a dead channel)", reads)
	}
	if closed != 1 {
		t.Errorf("Close called %d times, want 1 — the client must be released on the error path", closed)
	}
}

// TestIPCSignalLoop_ErrorAfterTrafficStillStops covers the realistic sequence:
// normal messages flow, then the connection dies mid-stream.
func TestIPCSignalLoop_ErrorAfterTrafficStillStops(t *testing.T) {
	f := newFakeIPC(
		ipcStep{msg: msg(1)},
		ipcStep{msg: msg(2)},
		ipcStep{err: errors.New("connection lost")},
	)
	runLoop(t, f)

	reads, closed := f.counts()
	if reads != 3 {
		t.Errorf("Read called %d times, want 3 (two messages then the error)", reads)
	}
	if closed != 1 {
		t.Errorf("Close called %d times, want 1", closed)
	}
}

func TestIPCSignalLoop_ShutdownMessageStopsLoop(t *testing.T) {
	f := newFakeIPC(ipcStep{msg: msg(skyenv.IPCShutdownMessageType)})
	runLoop(t, f)

	reads, closed := f.counts()
	if reads != 1 {
		t.Errorf("Read called %d times, want 1 — the shutdown message ends the loop", reads)
	}
	if closed != 1 {
		t.Errorf("Close called %d times, want 1", closed)
	}
}

// TestIPCSignalLoop_IgnoresOtherMessageTypes checks that only the shutdown type ends the
// handler, including golang-ipc's negative internal types.
func TestIPCSignalLoop_IgnoresOtherMessageTypes(t *testing.T) {
	f := newFakeIPC(
		ipcStep{msg: msg(-1)}, // internal status message
		ipcStep{msg: msg(1)},
		ipcStep{msg: msg(skyenv.IPCShutdownMessageType + 1)}, // adjacent, must not match
		ipcStep{msg: msg(skyenv.IPCShutdownMessageType)},
	)
	runLoop(t, f)

	if reads, _ := f.counts(); reads != 4 {
		t.Errorf("Read called %d times, want 4 — only the shutdown type should end the loop", reads)
	}
}

// TestIPCSignalLoop_NilMessageIsSkipped — Read may hand back (nil, nil); the
// loop must not deref it. Without the `if m != nil` guard this panics.
func TestIPCSignalLoop_NilMessageIsSkipped(t *testing.T) {
	f := newFakeIPC(
		ipcStep{}, // nil message, nil error
		ipcStep{msg: msg(skyenv.IPCShutdownMessageType)},
	)
	runLoop(t, f)

	if reads, _ := f.counts(); reads != 2 {
		t.Errorf("Read called %d times, want 2 — a nil message is skipped, not fatal", reads)
	}
}

// TestHandleIPCSignal_NilClient checks that a failed StartClient cannot panic the handler.
// ipcStartupDelay is zeroed to skip the startup wait.
func TestHandleIPCSignal_NilClient(t *testing.T) {
	if appLog == nil {
		appLog = func(string, ...any) {}
	}
	prev := ipcStartupDelay
	ipcStartupDelay = 0
	t.Cleanup(func() { ipcStartupDelay = prev })

	done := make(chan struct{})
	go func() {
		defer close(done)
		handleIPCSignal(nil) // must return, not deref
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handleIPCSignal(nil) did not return")
	}
}
