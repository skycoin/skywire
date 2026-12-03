package browseui

import (
	"os"
	"strings"
	"testing"
)

// TestDeskBootHasNoCodeBeforeItsHeader guards the shape of desk-boot.js: the
// file opens with its header comment and every statement lives inside the
// skywireDeskBoot definition. A block that lands OUTSIDE it runs at load time
// against names that only exist inside — which is exactly what shipped once
// (a terminal-window insert anchored on a line that occurs twice), throwing
// "opts is not defined" before skywireDeskBoot was ever defined and leaving
// the native hypervisor page blank.
func TestDeskBootHasNoCodeBeforeItsHeader(t *testing.T) {
	b, err := os.ReadFile("desk-boot.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.HasPrefix(src, "// pkg/wasmhv/browseui/desk-boot.js") {
		first, _, _ := strings.Cut(src, "\n")
		t.Fatalf("desk-boot.js must open with its header comment; first line is %q", first)
	}
	if !strings.Contains(src, "skywireDeskBoot") {
		t.Fatal("desk-boot.js does not define skywireDeskBoot")
	}
	// The boot options exist only inside the function that receives them, so
	// no code before its definition may touch them. Comments are allowed to
	// mention the name; code is not.
	before, _, ok := strings.Cut(src, "globalThis.skywireDeskBoot = function (opts)")
	if !ok {
		t.Fatal("cannot locate the skywireDeskBoot definition")
	}
	for i, line := range strings.Split(before, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "//") {
			continue
		}
		if strings.Contains(l, "opts.") {
			t.Fatalf("line %d references opts before skywireDeskBoot is defined: %q", i+1, l)
		}
	}
}

// TestDeskBootAttachBuildsTheWSPeer pins the attached boot: when the page is
// served with attach:{pk,path}, the visor the desk starts is told to hold ONE
// WebSocket transport back to the page origin (--ws-peer <pk>@<ws(s)://origin
// + path>) and to stay off public autoconnect; every other boot clears both,
// since autoconfig records them in skywire.conf. The address comes from
// location, so the same page works on any hostname the host is reached by.
func TestDeskBootAttachBuildsTheWSPeer(t *testing.T) {
	b, err := os.ReadFile("desk-boot.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		"if (opts.attach && opts.attach.pk)",
		"location.host + (opts.attach.path || '/tp/ws')",
		"' --disable-public-autoconn --ws-peer ' + opts.attach.pk + '@' + tpURL",
		"if (!attachOrigin) {",
		"autoconfigCmd += ' --disable-public-autoconn=false --ws-peer='",
		"new URLSearchParams(location.search).get('loglvl')",
		"autoconfigCmd += ' --loglvl ' + loglvl",
		"initCmd: startVisor ? autoconfigCmd : ''",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("desk-boot.js lacks %q", want)
		}
	}
}

// TestDeskBootBrowseErrorIsNotTheSites pins the browse error page: when the
// visor answers instead of the site (no proxy session, a dial failure), the page
// says so, so a 502 from the visor does not read as the site's own reply.
func TestDeskBootBrowseErrorIsNotTheSites(t *testing.T) {
	b, err := os.ReadFile("desk-boot.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Contains(src, "proxyError('skywire browse: ' + t") {
		t.Fatal("a visor error is still shown as a bare 'skywire browse:' line")
	}
	if n := strings.Count(src, "proxyError('<b>Not fetched. The visor answered this, not the site.</b><br>' + t"); n != 2 {
		t.Fatalf("want the visor-answered heading on both browse transports, found %d", n)
	}
}

// TestDeskBootEphemeralPersistsNothing pins ephemeral mode's wiring: the exec
// worker is handed no snapshot DB, the in-page path skips jsfs persistence,
// the session flag is neither read nor written, and itch.zone is on the
// shared-origin list. desk-boot.test.js covers the detection itself.
func TestDeskBootEphemeralPersistsNothing(t *testing.T) {
	b, err := os.ReadFile("desk-boot.js")
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout has CRLF line endings; one want below spans lines.
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, want := range []string{
		"var SHARED_ORIGIN_HOSTS = ['itch.zone'];",
		"persistDB: ephemeral ? '' : (opts.persistDB || 'skywire-desk')",
		"if (ephemeral) return { restored: false };\n\t\t\t\treturn jsfs.persist.enable(",
		"if (ephemeral) return null;",
		"if (ephemeral) return; // writes nothing to storage",
		"globalThis.__SKYWIRE_EPHEMERAL__ = true;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("desk-boot.js lacks %q", want)
		}
	}
}
