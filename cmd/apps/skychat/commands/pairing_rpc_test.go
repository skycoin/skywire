// Package commands cmd/apps/skychat/commands/pairing_rpc_test.go c4-app-chat
//
// Tests for the retry-on-shutdown logic. The watchdog and dial paths are covered by e2e tests.

package commands

import (
	"context"
	"errors"
	"testing"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func init() {
	// appLog is nil until RunSkychat sets it, so install a no-op.
	if appLog == nil {
		appLog = func(string, ...any) {}
	}
}

func TestIsRPCShutdown(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"unrelated", errors.New("boom"), false},
		{"rpc.ErrShutdown direct", rpc.ErrShutdown, true},
		{"rpc.ErrShutdown wrapped", &wrapErr{rpc.ErrShutdown}, true},
		{"string form", errors.New("connection is shut down"), true},
		{"closed conn", errors.New("use of closed network connection"), true},
		{"deadline exceeded", context.DeadlineExceeded, true},
		{"non-shutdown timeout", errors.New("i/o timeout"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isRPCShutdown(c.err); got != c.want {
				t.Fatalf("isRPCShutdown(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

// wrapErr is a minimal error wrapper that forwards Unwrap so
// errors.Is can traverse to the inner sentinel.
type wrapErr struct{ inner error }

func (w *wrapErr) Error() string { return "wrap: " + w.inner.Error() }
func (w *wrapErr) Unwrap() error { return w.inner }

// sentinelAPI carries an id so the test can tell the old client from the redialed one. Calling
// any API method panics.
type sentinelAPI struct {
	visorAPIShim
	id int
}

// visorAPIShim is embedded so that sentinelAPI satisfies visor.API.
type visorAPIShim struct{ visorapi.API }

func TestPairRPCDoRetryOnShutdown(t *testing.T) {
	t.Run("no client returns unavailable", func(t *testing.T) {
		err := pairRPCDo("Op",
			func() visorapi.API { return nil },
			func(string) visorapi.API { return nil },
			func(visorapi.API) error { t.Fatal("fn must not be called"); return nil },
		)
		if !errors.Is(err, errPairRPCUnavailable) {
			t.Fatalf("want errPairRPCUnavailable, got %v", err)
		}
	})

	t.Run("success on first call: no redial", func(t *testing.T) {
		first := &sentinelAPI{id: 1}
		calls := 0
		redials := 0
		err := pairRPCDo("Op",
			func() visorapi.API { return first },
			func(string) visorapi.API { redials++; return &sentinelAPI{id: 2} },
			func(c visorapi.API) error {
				calls++
				if c != first {
					t.Fatalf("call %d: unexpected client", calls)
				}
				return nil
			},
		)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if calls != 1 || redials != 0 {
			t.Fatalf("calls=%d redials=%d, want 1/0", calls, redials)
		}
	})

	t.Run("non-shutdown error returns immediately", func(t *testing.T) {
		first := &sentinelAPI{id: 1}
		boom := errors.New("transport refused")
		calls := 0
		redials := 0
		err := pairRPCDo("Op",
			func() visorapi.API { return first },
			func(string) visorapi.API { redials++; return &sentinelAPI{id: 2} },
			func(visorapi.API) error { calls++; return boom },
		)
		if !errors.Is(err, boom) {
			t.Fatalf("want boom, got %v", err)
		}
		if calls != 1 || redials != 0 {
			t.Fatalf("calls=%d redials=%d, want 1/0", calls, redials)
		}
	})

	t.Run("shutdown triggers exactly one redial+retry", func(t *testing.T) {
		first := &sentinelAPI{id: 1}
		second := &sentinelAPI{id: 2}
		calls := 0
		redials := 0
		err := pairRPCDo("Op",
			func() visorapi.API { return first },
			func(string) visorapi.API { redials++; return second },
			func(c visorapi.API) error {
				calls++
				switch calls {
				case 1:
					if c != first {
						t.Fatalf("call 1: want first client")
					}
					return rpc.ErrShutdown
				case 2:
					if c != second {
						t.Fatalf("call 2: want second client")
					}
					return nil
				default:
					t.Fatalf("unexpected call %d", calls)
					return nil
				}
			},
		)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if calls != 2 || redials != 1 {
			t.Fatalf("calls=%d redials=%d, want 2/1", calls, redials)
		}
	})

	t.Run("redial fails: surface unavailable", func(t *testing.T) {
		first := &sentinelAPI{id: 1}
		calls := 0
		redials := 0
		err := pairRPCDo("Op",
			func() visorapi.API { return first },
			func(string) visorapi.API { redials++; return nil },
			func(visorapi.API) error { calls++; return rpc.ErrShutdown },
		)
		if !errors.Is(err, errPairRPCUnavailable) {
			t.Fatalf("want errPairRPCUnavailable, got %v", err)
		}
		if calls != 1 || redials != 1 {
			t.Fatalf("calls=%d redials=%d, want 1/1", calls, redials)
		}
	})

	t.Run("second call also shutdown: surface that err", func(t *testing.T) {
		first := &sentinelAPI{id: 1}
		second := &sentinelAPI{id: 2}
		calls := 0
		redials := 0
		err := pairRPCDo("Op",
			func() visorapi.API { return first },
			func(string) visorapi.API { redials++; return second },
			func(visorapi.API) error { calls++; return rpc.ErrShutdown },
		)
		if !errors.Is(err, rpc.ErrShutdown) {
			t.Fatalf("want rpc.ErrShutdown, got %v", err)
		}
		// No second retry — only one redial per call.
		if calls != 2 || redials != 1 {
			t.Fatalf("calls=%d redials=%d, want 2/1", calls, redials)
		}
	})
}

// TestPairRPCGet_FollowsInProcessVisorRestart checks that pairRPCGet swaps to a restarted
// visor's new API.
func TestPairRPCGet_FollowsInProcessVisorRestart(t *testing.T) {
	withLifecycleEnv(t)
	pairEnable = true
	pairRPCMu.Lock()
	prev := pairRPC
	pairRPCMu.Unlock()
	first, second := &sentinelAPI{id: 1}, &sentinelAPI{id: 2}
	visorapi.RegisterLocalAPI(first)
	t.Cleanup(func() {
		visorapi.UnregisterLocalAPI(second)
		pairRPCMu.Lock()
		pairRPC, pairRPCLocalGen = prev, 0
		pairRPCMu.Unlock()
	})
	connectPairRPCLocked("test")
	gen := pairRPCGeneration.Load()

	visorapi.UnregisterLocalAPI(first)
	visorapi.RegisterLocalAPI(second)
	cli := pairRPCGet()
	if cli == nil {
		t.Fatal("no client after the in-process visor restarted")
	}
	if got := pairRPCGeneration.Load(); got == gen {
		t.Error("pairRPCGeneration did not move, so the group loop would not backfill")
	}
	pairRPCMu.RLock()
	defer pairRPCMu.RUnlock()
	if pairRPCLocalGen != visorapi.LocalAPIGeneration() {
		t.Errorf("held generation %d, registered %d", pairRPCLocalGen, visorapi.LocalAPIGeneration())
	}
}

// A timed out call may still be carried out by the visor, so one that sends
// is not made again. One that only reads is.
func TestPairRPCDoTimeoutRepeat(t *testing.T) {
	for op, want := range map[string]int{"GroupSend": 1, "GroupList": 2} {
		calls := 0
		err := pairRPCDo(op,
			func() visorapi.API { return &sentinelAPI{id: 1} },
			func(string) visorapi.API { return &sentinelAPI{id: 2} },
			func(visorapi.API) error { calls++; return context.DeadlineExceeded },
		)
		if !errors.Is(err, context.DeadlineExceeded) || calls != want {
			t.Errorf("%s: %d calls (%v), want %d", op, calls, err, want)
		}
	}
}
