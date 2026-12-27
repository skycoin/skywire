// Package rewardsserver pkg/deployment/rewards/server/shared_output.go c3-app-rewards
package rewardsserver

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"regexp"
	"sync"
	"time"
)

// sharedOutputAge is how long the readers of a public page share one command output.
const sharedOutputAge = time.Minute

// pool2WeightLine precedes the pool 2 rate in the statistics of the usual exponent.
const pool2WeightLine = "Skycoin Per Pool 2 Weight Unit: "

type commandOutput struct {
	mu   sync.Mutex
	made time.Time
	out  []byte
	err  error
}

var commandOutputs sync.Map // command to *commandOutput

// sharedOutput is the output of command, run again only when the last one is a minute old.
func sharedOutput(command string, run func() ([]byte, error)) ([]byte, error) {
	v, _ := commandOutputs.LoadOrStore(command, &commandOutput{})
	c := v.(*commandOutput)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.made.IsZero() || time.Since(c.made) > sharedOutputAge {
		c.out, c.err = run()
		c.made = time.Now()
	}
	return c.out, c.err
}

// heavyPage lets at most limit requests build a page at once. The others wait.
func heavyPage(limit int, h http.HandlerFunc) http.HandlerFunc {
	slots := make(chan struct{}, limit)
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			h(w, r)
		case <-r.Context().Done():
		}
	}
}

var logFinished = regexp.MustCompile("finished[^\n]*\n?$")

// followLog hands the lines of a log to show, then those added to it, until its last
// line says finished or nothing was added for quiet.
func followLog(ctx context.Context, path string, every, quiet time.Duration, show func(lines []byte)) {
	var offset int64
	for grown := time.Now(); time.Since(grown) < quiet; {
		added := readFrom(path, offset)
		added = added[:bytes.LastIndexByte(added, '\n')+1]
		if len(added) > 0 {
			offset += int64(len(added))
			grown = time.Now()
			show(added)
			if logFinished.Match(added) {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func readFrom(path string, offset int64) []byte {
	f, err := os.Open(path) //nolint:gosec // the log of the work dir
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	b, _ := io.ReadAll(f) //nolint:errcheck // what was read is shown
	return b
}
