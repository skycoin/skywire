package main

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// labelAction marks a PR whose release note asks operators to act.
const labelAction = "release-note: action"

const captionOther = "Other"

type pullRequest struct {
	Number int
	Title  string
	Author string
	Labels []string
	Body   string
}

// captionRule maps title prefixes to one caption. A prefix matches by exact
// name, or by name prefix when it ends in a star.
type captionRule struct {
	caption  string
	prefixes []string
}

// captionTable lists the captions in the order they appear in the notes.
var captionTable = []captionRule{
	{"Skychat", []string{"skychat*", "call", "voice", "group", "skymail", "mail", "bridge"}},
	{"Rewards", []string{"rewards*", "reward"}},
	{"Routing and transports", []string{"router", "routing", "mux", "skyroute", "transport", "tp", "tpviz", "noise", "stcpr", "sudph", "webrtc", "stcp", "route", "setup"}},
	{"Forwarding and proxy", []string{"skynet*", "serve", "skysocks*", "proxy*", "vpn", "resolver", "addrresolver"}},
	{"Visor", []string{"visor*", "launcher", "apps", "app", "appcommon", "appserver", "appnet", "config", "pty", "logging", "history"}},
	{"Web UI", []string{"ui2", "hvui", "ui", "wasmhv", "wasmdesk", "desk", "deskhost", "hypervisorui", "browseui", "netview", "skycloud"}},
	{"CLI", []string{"cli", "clivisor", "skywire-cli"}},
	{"Mobile", []string{"android*", "fdroid", "fastlane"}},
	{"dmsg and services", []string{"dmsg*", "deployment", "svc", "services", "ar", "sd", "ut", "tpd", "cxo*", "skyobject", "treestore", "discovery", "disc", "bbolthealth"}},
	{"Build and release", []string{"ci", "ci_scripts", "release*", "releasesig", "packaging", "deps", "docs", "changelog", "makefile", "make", "build", "scripts", "docker"}},
}

// prefixSkipped holds path segments that name a layer, not a subject.
var prefixSkipped = map[string]bool{
	"pkg": true, "cmd": true, "internal": true, "all": true, "commands": true,
	"cmdutil": true, "util": true, "api": true, "server": true, "node": true,
}

// prefixContextual lists prefixes that mean Rewards when the title is about
// rewards and something else otherwise.
var prefixContextual = map[string]bool{"tpd": true, "store": true}

var (
	titlePrefixPattern = regexp.MustCompile(`^([^\s:]+(?:,\s*[^\s:]+)*):\s+(.+)$`)
	scopedPattern      = regexp.MustCompile(`^([a-z]+)\(([^)]*)\)$`)
	internalPattern    = regexp.MustCompile(`(?i)\b(tests?|flak(?:e|y)|lint|refactor|rename|retag)\b`)
	operatorsPattern   = regexp.MustCompile(`(?im)^\s*Operators:\s*(.+?)\s*$`)
)

// internalPrefixes mark a PR that changes no behavior a user can see.
var internalPrefixes = map[string]bool{"ci": true, "ci_scripts": true, "deps": true, "scripts": true, "make": true, "makefile": true}

// PrefixList splits a title like `a/b, c: summary` into its prefixes and the
// summary. A title without a prefix list returns no prefixes.
func PrefixList(title string) (prefixes []string, summary string) {
	title = strings.TrimSpace(title)
	if strings.HasPrefix(strings.ToLower(title), "wasm desk:") {
		title = "wasmdesk" + title[len("wasm desk"):]
	}
	m := titlePrefixPattern.FindStringSubmatch(title)
	if m == nil {
		if strings.HasPrefix(strings.ToLower(title), "bump ") {
			return []string{"deps"}, title
		}
		return nil, title
	}
	for _, p := range strings.Split(m[1], ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if s := scopedPattern.FindStringSubmatch(p); s != nil {
			p = s[1]
			if strings.HasPrefix(s[2], "deps") {
				p = "deps"
			}
		}
		if p != "" {
			prefixes = append(prefixes, p)
		}
	}
	return prefixes, m[2]
}

func captionMatch(segment string) string {
	for _, rule := range captionTable {
		for _, p := range rule.prefixes {
			if segment == p || (strings.HasSuffix(p, "*") && strings.HasPrefix(segment, strings.TrimSuffix(p, "*"))) {
				return rule.caption
			}
		}
	}
	return ""
}

// CaptionList returns every caption a title touches, in table order. A title
// matching nothing gets Other.
func CaptionList(prefixes []string, summary string) []string {
	rewardTitle := strings.Contains(strings.ToLower(summary), "reward")
	found := map[string]bool{}
	for _, prefix := range prefixes {
		for _, segment := range strings.Split(prefix, "/") {
			switch {
			case prefixSkipped[segment]:
				continue
			case prefixContextual[segment] && rewardTitle:
				found["Rewards"] = true
			case segment == "store":
				continue
			default:
				if c := captionMatch(segment); c != "" {
					found[c] = true
				}
			}
		}
	}
	var out []string
	for _, rule := range captionTable {
		if found[rule.caption] {
			out = append(out, rule.caption)
		}
	}
	if len(out) == 0 {
		out = []string{captionOther}
	}
	return out
}

// PullInternal reports whether a PR changes only tests, CI or structure.
func PullInternal(prefixes []string, summary string) bool {
	if internalPattern.MatchString(summary) {
		return true
	}
	if len(prefixes) == 0 {
		return false
	}
	for _, p := range prefixes {
		for _, segment := range strings.Split(p, "/") {
			if !internalPrefixes[segment] {
				return false
			}
		}
	}
	return true
}

// PullAction returns the operator instruction of a PR that needs action.
func PullAction(pr pullRequest) (text string, needed bool) {
	if m := operatorsPattern.FindStringSubmatch(pr.Body); m != nil {
		return m[1], true
	}
	for _, l := range pr.Labels {
		if strings.EqualFold(l, labelAction) {
			return "", true
		}
	}
	return "", false
}

func entryLine(pr pullRequest, summary string) string {
	return fmt.Sprintf("* %s (#%d) by @%s", summary, pr.Number, pr.Author)
}

// NotesRender writes the grouped release notes. Footer holds the New
// Contributors and Full Changelog text from GitHub, written as is.
func NotesRender(prs []pullRequest, footer string) string {
	sorted := append([]pullRequest(nil), prs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Number < sorted[j].Number })

	user := map[string][]string{}
	internal := map[string][]string{}
	var actions []string
	for _, pr := range sorted {
		prefixes, summary := PrefixList(pr.Title)
		line := entryLine(pr, summary)
		if text, needed := PullAction(pr); needed {
			a := line
			if text != "" {
				a += "\n  Operators: " + text
			}
			actions = append(actions, a)
		}
		target := user
		if PullInternal(prefixes, summary) {
			target = internal
		}
		for _, c := range CaptionList(prefixes, summary) {
			target[c] = append(target[c], line)
		}
	}

	order := make([]string, 0, len(captionTable)+1)
	for _, r := range captionTable {
		order = append(order, r.caption)
	}
	order = append(order, captionOther)

	var b strings.Builder
	b.WriteString("## What's Changed\n")
	if len(actions) > 0 {
		b.WriteString("\n### Needs action\n\n" + strings.Join(actions, "\n") + "\n")
	}
	for _, c := range order {
		if len(user[c]) > 0 {
			fmt.Fprintf(&b, "\n### %s\n\n%s\n", c, strings.Join(user[c], "\n"))
		}
	}
	if footer = strings.TrimSpace(footer); footer != "" {
		b.WriteString("\n" + footer + "\n")
	}
	if len(internal) > 0 {
		b.WriteString("\n<details><summary>Internal</summary>\n")
		for _, c := range order {
			if len(internal[c]) > 0 {
				fmt.Fprintf(&b, "\n### %s\n\n%s\n", c, strings.Join(internal[c], "\n"))
			}
		}
		b.WriteString("\n</details>\n")
	}
	return b.String()
}

var generatedLinePattern = regexp.MustCompile(`^\* (.+) by @(\S+) in \S+/pull/(\d+)\s*$`)

// GeneratedParse reads the body GitHub generates and returns its PR lines and
// the footer, which is every line after the PR list.
func GeneratedParse(body string) (prs []pullRequest, footer string) {
	var rest []string
	for _, line := range strings.Split(body, "\n") {
		if m := generatedLinePattern.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[3])
			if err != nil {
				continue
			}
			prs = append(prs, pullRequest{Number: n, Title: m[1], Author: m[2]})
			continue
		}
		if strings.HasPrefix(line, "## What's Changed") {
			continue
		}
		rest = append(rest, line)
	}
	return prs, strings.TrimSpace(strings.Join(rest, "\n"))
}
