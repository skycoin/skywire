// Package deskhost pkg/wasmhv/deskhost/shell_ready.go c3-vis-wasm
package deskhost

import "time"

// A session is built on a goroutine, and websh draws its FIRST prompt later
// still, once it has sourced the rc file. A command handed over as soon as the
// session exists is therefore echoed (Session.Submit writes the line at once)
// before that prompt: the terminal shows the command, then the prompt, then
// the command's output. waitPrompt holds the line back until the prompt is on
// screen, so a first command reads like typing: prompt, command, output.
const (
	promptPoll  = 10 * time.Millisecond
	promptLimit = 15 * time.Second
)

// waitPrompt polls prompted every poll until it reports true or limit passes,
// and reports which. A shell that never draws a prompt must not strand its
// command forever, so callers run it anyway on false.
func waitPrompt(prompted func() bool, poll, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for !prompted() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(poll)
	}
	return true
}
