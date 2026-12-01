package skysocks

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// TestFirstByteWatch_CutsAStalledReply pins that a :443 stream whose exit
// answers the CONNECT and then sends nothing after the browser spoke is cut at
// tunnel.first_byte_timeout and counted as an exit failure.
func TestFirstByteWatch_CutsAStalledReply(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	skysettings.Apply(map[string]int64{skysettings.TunnelFirstByteTimeout: int64(200 * time.Millisecond)})

	c := &Client{}
	local, exit := net.Pipe()
	defer exit.Close() //nolint:errcheck
	w := c.firstByteWatch(local)

	go func() {
		_, _ = exit.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}) //nolint:errcheck
		_, _ = io.Copy(io.Discard, exit)                        //nolint:errcheck
	}()
	reply := make([]byte, 10)
	if _, err := io.ReadFull(w, reply); err != nil {
		t.Fatalf("CONNECT reply: %v", err)
	}
	if _, err := w.Write([]byte("client hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	start := time.Now()
	_, err := w.Read(make([]byte, 1))
	if !isTimeout(err) {
		t.Fatalf("read err = %v, want a timeout", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("cut after %v, want about 200ms", d)
	}
	if got := c.ExitFailures(); got != 1 {
		t.Fatalf("ExitFailures = %d, want 1", got)
	}
}

// TestFirstByteWatch_ReplyClearsTheDeadline pins that once the exit replies,
// a slow transfer after it is never cut by the watch.
func TestFirstByteWatch_ReplyClearsTheDeadline(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	skysettings.Apply(map[string]int64{skysettings.TunnelFirstByteTimeout: int64(100 * time.Millisecond)})

	c := &Client{}
	local, exit := net.Pipe()
	defer exit.Close() //nolint:errcheck
	w := c.firstByteWatch(local)

	go func() {
		_, _ = io.ReadFull(exit, make([]byte, 5))                    //nolint:errcheck
		_, _ = exit.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0, 'h'}) //nolint:errcheck
		time.Sleep(400 * time.Millisecond)
		_, _ = exit.Write([]byte("rest")) //nolint:errcheck
	}()
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := io.ReadFull(w, make([]byte, 11)); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if _, err := io.ReadFull(w, make([]byte, 4)); err != nil {
		t.Fatalf("slow read after the reply was cut: %v", err)
	}
	if got := c.ExitFailures(); got != 0 {
		t.Fatalf("ExitFailures = %d, want 0", got)
	}
}

// TestFirstByteWatch_BrowserGivingUpCounts pins that a browser closing an
// unanswered stream counts against the exit once half the watch has passed,
// and not before.
func TestFirstByteWatch_BrowserGivingUpCounts(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	skysettings.Apply(map[string]int64{skysettings.TunnelFirstByteTimeout: int64(400 * time.Millisecond)})

	for _, c := range []struct {
		wait time.Duration
		want uint64
	}{{50 * time.Millisecond, 0}, {250 * time.Millisecond, 1}} {
		cl := &Client{}
		local, exit := net.Pipe()
		go io.Copy(io.Discard, exit) //nolint:errcheck
		w := cl.firstByteWatch(local)
		if _, err := w.Write([]byte("client hello")); err != nil {
			t.Fatalf("write: %v", err)
		}
		time.Sleep(c.wait)
		_ = w.Close()    //nolint:errcheck
		_ = w.Close()    //nolint:errcheck
		_ = exit.Close() //nolint:errcheck
		if got := cl.ExitFailures(); got != c.want {
			t.Fatalf("closed after %v: ExitFailures = %d, want %d", c.wait, got, c.want)
		}
	}
}
