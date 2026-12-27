// Package clirpc cmd/skywire-cli/commands/rpc/verbose.go c4-vis-cli
//
// Verbose log streaming for blocking CLI commands. Use OpenVerbose to drive the stream by
// hand or WithVerbose to wrap one operation. Both wait for the subscribe sentinel.
package clirpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
)

// VerboseFilter is the per-command filter spec passed to the
// gRPC StreamAppLogs request.
type VerboseFilter struct {
	// AppName matches by _module exact equality OR app/app_name
	// field. Empty when scoping by Modules only (e.g. dmsg curl).
	AppName string
	// Modules is a prefix list matched against the _module field.
	// OR-merged with AppName.
	Modules []string
	// Level is the minimum severity ("trace"|"debug"|"info"|"warn"|"error").
	// Empty defaults to "debug".
	Level string
}

// VerboseStream is a live subscription to the visor's master logger, written to stderr
// until ctx is canceled or Close is called.
type VerboseStream struct {
	grpc       *rpcgrpc.PingClient
	cancel     context.CancelFunc
	subscribed chan struct{}
	done       chan struct{}
}

// OpenVerbose streams matching entries to stderr. Call WaitSubscribed before the observed
// action and Close after. filter.AppName or filter.Modules must be set.
func OpenVerbose(ctx context.Context, rpcAddr string, filter VerboseFilter) (*VerboseStream, error) {
	return OpenVerboseTo(ctx, rpcAddr, filter, cmdutil.Stderr())
}

// OpenVerboseTo is OpenVerbose with an explicit writer, used by `cli proxy log` to stream
// to stdout.
func OpenVerboseTo(ctx context.Context, rpcAddr string, filter VerboseFilter, w io.Writer) (*VerboseStream, error) {
	if filter.AppName == "" && len(filter.Modules) == 0 {
		return nil, errors.New("verbose: filter requires AppName or Modules")
	}
	grpcClient, err := rpcgrpc.NewPingClient(rpcAddr)
	if err != nil {
		return nil, fmt.Errorf("verbose: gRPC dial failed: %w", err)
	}
	level := filter.Level
	if level == "" {
		level = "debug"
	}

	ctx, cancel := context.WithCancel(ctx)
	v := &VerboseStream{
		grpc:       grpcClient,
		cancel:     cancel,
		subscribed: make(chan struct{}),
		done:       make(chan struct{}),
	}
	go func() {
		defer close(v.done)
		defer cancel()
		defer grpcClient.Close() //nolint:errcheck,gosec
		err := grpcClient.StreamAppLogs(ctx, filter.AppName, false, level, filter.Modules, v.subscribed, func(e *rpcgrpc.AppLogEntry) {
			emitEntry(w, e)
		})
		if err != nil && ctx.Err() == nil {
			cmdutil.Eprintf("verbose stream ended: %v\n", err)
		}
	}()
	return v, nil
}

// WaitSubscribed blocks until the server confirms the subscription or the timeout fires.
// Callers usually proceed on DeadlineExceeded, as the stream may attach late.
func (v *VerboseStream) WaitSubscribed(ctx context.Context, timeout time.Duration) error {
	select {
	case <-v.subscribed:
		return nil
	case <-time.After(timeout):
		cmdutil.Eprintln("verbose: subscription not confirmed within timeout; proceeding anyway")
		return context.DeadlineExceeded
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close ends the stream and waits for its goroutine to exit.
func (v *VerboseStream) Close() {
	v.cancel()
	<-v.done
}

// verboseFormatter mirrors the visor's MasterLogger formatter. ForceFormatting keeps
// output stable when stderr is not a terminal.
var verboseFormatter = &logging.TextFormatter{
	FullTimestamp:      true,
	AlwaysQuoteStrings: true,
	QuoteEmptyFields:   true,
	ForceFormatting:    true,
	TimestampFormat:    "2006-01-02T15:04:05.0000Z07:00",
}

// emitEntry writes one entry to w in the visor's MasterLogger format.
func emitEntry(w io.Writer, e *rpcgrpc.AppLogEntry) {
	level, err := logging.LevelFromString(e.Level)
	if err != nil {
		level = logging.DebugLevel
	}
	data := logging.Fields{}
	if e.Module != "" {
		data["_module"] = e.Module
	}
	for k, v := range e.GetFields() {
		data[k] = v
	}
	entry := &logging.Entry{
		Time:    time.Unix(0, e.TimestampNs),
		Level:   level,
		Message: e.Message,
		Data:    data,
	}
	b, fErr := verboseFormatter.Format(entry)
	if fErr != nil {
		// Should be unreachable; fall back to a plain line so
		// the user still sees something on a formatter glitch.
		fmt.Fprintf(w, "[%s] %s [%s]: %s\n", entry.Time.Format(time.RFC3339Nano), e.Level, e.Module, e.Message) //nolint:errcheck,gosec
		return
	}
	_, _ = w.Write(b) //nolint:errcheck
}
