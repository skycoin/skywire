//go:build linux

// Package commands cmd/skywire/commands/docs_test.go c4-vis-cli
package commands

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/flags"
)

// docsHistory are records and proposals: they name commands of their time.
var docsHistory = regexp.MustCompile(`(^|/)(CHANGELOG|Drafts)\.md$|^bench/|^docs/design/|rfc|RFC|testdata/|^android/implementation-report\.md|^docs/skywire/`)

// docsNotInTree are the words after "skywire" that this package does not add to
// the tree: two commands and a flag of the main package, and a docker image.
var docsNotInTree = regexp.MustCompile(`^(cx|skycoin|--tui|--name=.*|skycoin/.*)$`)

// docsFiles lists the markdown files of the repository, without vendor.
func docsFiles(t *testing.T) (root string, files []string) {
	t.Helper()
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skip("not a git checkout")
	}
	root = strings.TrimSpace(string(out))
	out, err = exec.Command("git", "-C", root, "ls-files", "--cached", "--others", "--exclude-standard", "*.md").Output() //nolint:gosec
	require.NoError(t, err)
	for _, f := range strings.Fields(strings.ReplaceAll(string(out), " ", "\x00")) {
		f = strings.ReplaceAll(f, "\x00", " ")
		if !strings.HasPrefix(f, "vendor/") {
			files = append(files, f)
		}
	}
	return root, files
}

// TestDocsCommands checks each skywire command in the documentation against the
// command tree, as TestSkillsMatchCommandTree does for the skills.
func TestDocsCommands(t *testing.T) {
	flags.InstallHelpTree(RootCmd)
	root, files := docsFiles(t)
	for _, file := range files {
		if docsHistory.MatchString(file) {
			continue
		}
		text, err := os.ReadFile(filepath.Join(root, file)) //nolint:gosec
		if err != nil {
			continue
		}
		for _, command := range skillSegments(string(text)) {
			words := strings.Fields(command)
			// A "~" is a guess at a command without "skywire" in front.
			if words[0] != "skywire" || (len(words) > 1 && docsNotInTree.MatchString(words[1])) {
				continue
			}
			for _, problem := range checkSkillSegment(file, command) {
				t.Error(strings.TrimPrefix(problem, "skill "))
			}
			if cmd, _, err := RootCmd.Find(words[1:]); err == nil && cmd.Deprecated != "" {
				t.Errorf("%s: `%s` is deprecated: %s", file, command, cmd.Deprecated)
			}
		}
	}
}

var (
	docsInlineCode  = regexp.MustCompile("`[^`\n]+`")
	docsLink        = regexp.MustCompile(`\]\(<?([^)\s>]+)>?(?:\s+"[^"]*")?\)`)
	docsHeading     = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*#*$`)
	docsAnchorTag   = regexp.MustCompile(`(?:id|name)="([^"]+)"`)
	docsHeadingLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	docsNoAnchor    = regexp.MustCompile(`[^\p{L}\p{N}\p{M} _-]`)
	docsFence       = regexp.MustCompile("(?ms)^\\s*```.*?^\\s*```")
)

// docsAnchors returns the anchors GitHub gives the headings of a file.
func docsAnchors(text []byte) map[string]bool {
	anchors := map[string]bool{}
	text = docsFence.ReplaceAll(text, nil)
	for _, m := range docsHeading.FindAllSubmatch(text, -1) {
		h := docsHeadingLink.ReplaceAllString(string(m[1]), "$1")
		h = strings.ReplaceAll(docsNoAnchor.ReplaceAllString(strings.ToLower(h), ""), " ", "-")
		anchor := h
		for n := 1; anchors[anchor]; n++ {
			anchor = fmt.Sprintf("%s-%d", h, n)
		}
		anchors[anchor] = true
	}
	for _, m := range docsAnchorTag.FindAllSubmatch(text, -1) {
		anchors[string(m[1])] = true
	}
	return anchors
}

// TestDocsLinks checks that each relative link leads to a file and a heading
// that exist.
func TestDocsLinks(t *testing.T) {
	root, files := docsFiles(t)
	for _, file := range files {
		if strings.HasPrefix(file, "bench/") || strings.Contains(file, "testdata/") {
			continue
		}
		text, err := os.ReadFile(filepath.Join(root, file)) //nolint:gosec
		if err != nil {
			continue
		}
		prose := docsInlineCode.ReplaceAll(docsFence.ReplaceAll(text, nil), nil)
		for _, m := range docsLink.FindAllSubmatch(prose, -1) {
			link := string(m[1])
			if strings.Contains(link, ":") || strings.HasPrefix(link, "/") {
				continue
			}
			target, anchor, _ := strings.Cut(link, "#")
			target = strings.ReplaceAll(target, "%20", " ")
			full := filepath.Join(root, file)
			if target != "" {
				full = filepath.Join(root, filepath.Dir(file), target)
			}
			if _, err := os.Stat(full); err != nil { //nolint:gosec
				t.Errorf("%s: %s does not exist", file, link)
				continue
			}
			if anchor == "" || !strings.HasSuffix(full, ".md") {
				continue
			}
			if linked, err := os.ReadFile(full); err == nil && !docsAnchors(linked)[anchor] { //nolint:gosec
				t.Errorf("%s: %s has no such heading", file, link)
			}
		}
	}
}

// TestDocsIndex checks that the README links every document, as it says.
func TestDocsIndex(t *testing.T) {
	root, files := docsFiles(t)
	readme, err := os.ReadFile(filepath.Join(root, "README.md")) //nolint:gosec
	require.NoError(t, err)
	unlisted := regexp.MustCompile(`^README\.md$|^docs/skywire/.+/|^bench/|^\.github/|^\.claude/|testdata/`)
	for _, file := range files {
		if !unlisted.MatchString(file) && !bytes.Contains(readme, []byte("]("+strings.ReplaceAll(file, " ", "%20")+")")) {
			t.Errorf("README.md does not link %s", file)
		}
	}
}

// TestDocsReference checks that docs/skywire has a page for each command of
// this package, and none for a command that is gone. "make doc-gen" writes them.
func TestDocsReference(t *testing.T) {
	flags.InstallHelpTree(RootCmd)
	_, files := docsFiles(t)
	pages := map[string]bool{}
	for _, file := range files {
		page, inReference := strings.CutPrefix(file, "docs/skywire/")
		page = strings.TrimSuffix(page, "/README.md")
		if inReference && !docsNotInTree.MatchString(strings.Split(page, "/")[0]) {
			pages[page] = true
		}
	}
	var check func(cmd *cobra.Command, page string)
	check = func(cmd *cobra.Command, page string) {
		for _, c := range cmd.Commands() {
			if !c.IsAvailableCommand() || c.Name() == "completion" || c.Name() == "doc" {
				continue
			}
			sub := path.Join(page, c.Name())
			if !pages[sub] {
				t.Errorf("docs/skywire has no page for %s, run make doc-gen", c.CommandPath())
			}
			delete(pages, sub)
			check(c, sub)
		}
	}
	check(RootCmd, "")
	delete(pages, "README.md")
	for page := range pages {
		t.Errorf("docs/skywire/%s: there is no such command", page)
	}
}
