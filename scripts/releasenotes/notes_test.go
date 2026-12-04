package main

import (
	"flag"
	"os"
	"reflect"
	"testing"
)

var goldenUpdate = flag.Bool("update", false, "rewrite the golden file")

func TestPrefixCaptions(t *testing.T) {
	tests := []struct {
		title    string
		prefixes []string
		summary  string
		captions []string
		internal bool
	}{
		{"skychat: add mute", []string{"skychat"}, "add mute", []string{"Skychat"}, false},
		{"skychat/call, visor, ui2: keep calls ringing", []string{"skychat/call", "visor", "ui2"}, "keep calls ringing", []string{"Skychat", "Visor", "Web UI"}, false},
		{"pkg/dmsg/dmsg: dial a fresh session", []string{"pkg/dmsg/dmsg"}, "dial a fresh session", []string{"dmsg and services"}, false},
		{"tpd/store: keep bw:prev 48 hours", []string{"tpd/store"}, "keep bw:prev 48 hours", []string{"dmsg and services"}, false},
		{"tpd/store: count rewards by day", []string{"tpd/store"}, "count rewards by day", []string{"Rewards"}, false},
		{"rewards, tpd: confirm transports", []string{"rewards", "tpd"}, "confirm transports", []string{"Rewards", "dmsg and services"}, false},
		{"all: bump skycoin to b6e6c0c", []string{"all"}, "bump skycoin to b6e6c0c", []string{"Other"}, false},
		{"fix a crash on startup", nil, "fix a crash on startup", []string{"Other"}, false},
		{"Bump x from 1 to 2", []string{"deps"}, "Bump x from 1 to 2", []string{"Build and release"}, true},
		{"build(deps-dev): bump y", []string{"deps"}, "bump y", []string{"Build and release"}, true},
		{"ci: pin the runner", []string{"ci"}, "pin the runner", []string{"Build and release"}, true},
		{"router: fix the flaky test", []string{"router"}, "fix the flaky test", []string{"Routing and transports"}, true},
		{"releasesig, cli: sign checksums", []string{"releasesig", "cli"}, "sign checksums", []string{"CLI", "Build and release"}, false},
		{"android-sh: add a terminal", []string{"android-sh"}, "add a terminal", []string{"Mobile"}, false},
		{"wasm desk: ephemeral mode", []string{"wasmdesk"}, "ephemeral mode", []string{"Web UI"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			prefixes, summary := PrefixList(tc.title)
			if !reflect.DeepEqual(prefixes, tc.prefixes) || summary != tc.summary {
				t.Fatalf("PrefixList = %v, %q", prefixes, summary)
			}
			if got := CaptionList(prefixes, summary); !reflect.DeepEqual(got, tc.captions) {
				t.Errorf("CaptionList = %v, want %v", got, tc.captions)
			}
			if got := PullInternal(prefixes, summary); got != tc.internal {
				t.Errorf("PullInternal = %v, want %v", got, tc.internal)
			}
		})
	}
}

func TestPullAction(t *testing.T) {
	if text, needed := PullAction(pullRequest{Body: "x\nOperators: rerun config gen\ny"}); !needed || text != "rerun config gen" {
		t.Errorf("operators line: %q %v", text, needed)
	}
	if _, needed := PullAction(pullRequest{Labels: []string{"release-note: action"}}); !needed {
		t.Error("label not detected")
	}
	if _, needed := PullAction(pullRequest{Body: "nothing"}); needed {
		t.Error("false positive")
	}
}

func TestNotesRenderGolden(t *testing.T) {
	prs := []pullRequest{
		{Number: 12, Title: "skychat, ui2: mute chats", Author: "a"},
		{Number: 10, Title: "rewards: pay on confirmed transports", Author: "b", Body: "Operators: update to the new version first"},
		{Number: 11, Title: "router: fix the flaky test", Author: "a"},
		{Number: 13, Title: "all: bump skycoin", Author: "c", Labels: []string{"release-note: action"}},
		{Number: 14, Title: "ci: pin the runner", Author: "dependabot[bot]"},
		{Number: 15, Title: "cli: add a flag", Author: "b"},
	}
	footer := "## New Contributors\n* @c made their first contribution in https://github.com/o/r/pull/13\n\n**Full Changelog**: https://github.com/o/r/compare/v1...v2"
	got := NotesRender(prs, footer)
	const golden = "testdata/notes.golden.md"
	if *goldenUpdate {
		if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("notes differ from %s\n--- got\n%s", golden, got)
	}
}

func TestGeneratedParse(t *testing.T) {
	body := "## What's Changed\n* skychat: add x by @a in https://github.com/o/r/pull/5\n\n## New Contributors\n* @a made their first contribution in https://github.com/o/r/pull/5\n\n**Full Changelog**: https://github.com/o/r/compare/v1...v2\n"
	prs, footer := GeneratedParse(body)
	if len(prs) != 1 || prs[0].Number != 5 || prs[0].Author != "a" || prs[0].Title != "skychat: add x" {
		t.Fatalf("prs = %+v", prs)
	}
	if footer == "" || footer[:16] != "## New Contribut" {
		t.Errorf("footer = %q", footer)
	}
}
