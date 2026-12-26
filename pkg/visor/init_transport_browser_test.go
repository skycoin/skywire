// Package visor pkg/visor/init_transport_browser_test.go c3-vis-core
package visor

import (
	"os"
	"regexp"
	"testing"
)

// TestBrowserSkipsSocketCarriers checks that the stcpr, sudph, quic and STUN inits keep
// their browser guard. It reads source because GOOS is never "js" on the test host.
func TestBrowserSkipsSocketCarriers(t *testing.T) {
	src, err := os.ReadFile("init_transport.go")
	if err != nil {
		t.Fatalf("read init_transport.go: %v", err)
	}
	for _, fn := range []string{
		"initStcprClient",
		"initSudphClient",
		"initQuicClient",
		"initStunClient",
	} {
		// The guard must be the FIRST thing the function does: past any dial or
		// bind it has already cost what it was meant to save.
		re := regexp.MustCompile(`(?s)func ` + fn + `\([^)]*\) error \{\s*if runtime\.GOOS == "js" \{`)
		if !re.Match(src) {
			t.Errorf("%s does not open with a runtime.GOOS == \"js\" guard; "+
				"a browser has no socket for it and autoconnect will dial it anyway", fn)
		}
	}
}
