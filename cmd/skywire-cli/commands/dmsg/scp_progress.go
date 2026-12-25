// Package clidmsg cmd/skywire-cli/commands/dmsg/scp_progress.go c4-vis-cli
package clidmsg

import (
	"fmt"
	"io"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgscp"
)

const (
	scpProgressInterval = 500 * time.Millisecond
	// scpProgressSamples is how many intervals the shown speed covers.
	scpProgressSamples = 10
	scpProgressWidth   = 50
)

// scpProgressStart shows the progress of a copy on stderr when that is a
// terminal. The returned func ends it and clears the line.
func scpProgressStart(progress func() (dmsgscp.TreeProgress, error)) (stop func()) {
	terminalFound, cols := cmdutil.StderrTerminal()
	if !terminalFound {
		return func() {}
	}
	width := scpProgressWidth
	if cols > 0 {
		// A line as wide as the terminal would wrap, and \r would not clear it.
		width = min(width, cols-1)
	}
	return scpProgressShow(cmdutil.Stderr(), width, scpProgressInterval, progress)
}

func scpProgressShow(w io.Writer, width int, interval time.Duration, progress func() (dmsgscp.TreeProgress, error)) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		var samples []int64
		shown := false
		for {
			select {
			case <-quit:
				if shown {
					fmt.Fprintf(w, "\r%*s\r", width, "") //nolint:errcheck
				}
				return
			case <-tick.C:
			}
			p, err := progress()
			if err != nil || p.Size == 0 {
				// Not copying yet, or a visor too old to tell.
				continue
			}
			copied, size := p.Copied, p.Size
			samples = append(samples, copied)
			if len(samples) > scpProgressSamples+1 {
				samples = samples[1:]
			}
			var speed float64
			if n := len(samples) - 1; n > 0 {
				speed = float64(copied-samples[0]) / (time.Duration(n) * interval).Seconds()
			}
			line := scpProgressLine(copied, size, speed)
			if p.Files > 1 {
				line = fmt.Sprintf("%d/%d ", p.FileNumber, p.Files) + line
			}
			fmt.Fprintf(w, "\r%-*.*s", width, width, line) //nolint:errcheck
			shown = true
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

// scpProgressLine is the percent, the size, the speed in bytes per second and
// the time left.
func scpProgressLine(copied, size int64, speed float64) string {
	line := fmt.Sprintf("%3d%% of %s", copied*100/size, humanBytes(uint64(size))) //nolint:gosec
	switch {
	case copied >= size:
		return line + ", waiting for the other side"
	case speed <= 0:
		return line
	}
	left := time.Duration(float64(size-copied) / speed * float64(time.Second)).Round(time.Second)
	return fmt.Sprintf("%s, %s/s, %s left", line, humanBytes(uint64(speed)), left)
}
