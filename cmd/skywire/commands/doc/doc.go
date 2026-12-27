// Package doc cmd/skywire/commands/doc/doc.go c4-vis-cli
//
// Generates one markdown page per command under docs/skywire/ from the live cobra tree.
// sanitize() replaces xpubs with the genesis address.
package doc

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/buildinfo"
)

var (
	outDir          string
	dryRun          bool
	maxLines        int
	captureMode     bool
	captureTimeout  time.Duration
	captureSkipNote bool
)

func init() {
	RootCmd.Flags().StringVarP(&outDir, "out", "o", "docs/skywire",
		"output directory for generated markdown")
	RootCmd.Flags().BoolVar(&dryRun, "dry-run", false,
		"print the list of files that would be written, don't write")
	RootCmd.Flags().IntVar(&maxLines, "max-lines", 30,
		"per-page line cap for captured command output (--capture only)")
	RootCmd.Flags().BoolVar(&captureMode, "capture", false,
		"run allowlisted state-printing commands against the local visor and embed their (truncated) output as a 'Sample output' section. Requires a running visor on --rpc; commands that fail are silently omitted")
	RootCmd.Flags().DurationVar(&captureTimeout, "capture-timeout", 5*time.Second,
		"per-command timeout when --capture is set")
	RootCmd.Flags().BoolVar(&captureSkipNote, "capture-skip-note", false,
		"when --capture fails for a command, omit the explanatory note instead of including 'Sample output unavailable: ...'")
}

// RootCmd is the hidden `doc` command, mounted by cmd/skywire/commands/root.go.
var RootCmd = &cobra.Command{
	Use:    "doc",
	Short:  "Regenerate docs/skywire/ from the live cobra tree",
	Hidden: true,
	Long: `Walk the cobra command tree rooted at the skywire binary and emit
one markdown page per command into the output directory, mirroring
the command hierarchy as nested directories. Replaces the hand-
maintained cmd/{skywire,skywire-cli,...}/README.md files which had
drifted and leaked private data.

Run from the repo root so the default --out path resolves:

  skywire doc                         # writes docs/skywire/...
  skywire doc --out /tmp/docs         # alternate output root
  skywire doc --dry-run               # list files, don't write
  skywire doc --capture               # also embed live state output
                                      # for allowlisted commands`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Run: func(cmd *cobra.Command, _ []string) {
		// Compute the buildinfo strings to scrub at Run time, not init, so tests can override
		// them with -ldflags.
		initBuildInfoReplacements()

		// The doc subcommand walks the *root* — skip itself plus the
		// `doc` command (writing its own page would be circular noise).
		root := cmd.Root()
		var pages []page
		collect(root, []string{}, &pages)

		if dryRun {
			for _, p := range pages {
				cmdutil.Println(p.path())
			}
			return
		}

		for _, p := range pages {
			full := filepath.Join(outDir, p.path())
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil { //nolint:gosec // docs are world-readable
				cmdutil.Eprintf("doc: mkdir %s: %v\n", filepath.Dir(full), err)
				cmdutil.Exit(1)
			}
			f, err := os.Create(full) //nolint:gosec // path derived deterministically from outDir + cobra command segments
			if err != nil {
				cmdutil.Eprintf("doc: create %s: %v\n", full, err)
				cmdutil.Exit(1)
			}
			if err := render(f, p); err != nil {
				_ = f.Close() //nolint:errcheck
				cmdutil.Eprintf("doc: render %s: %v\n", full, err)
				cmdutil.Exit(1)
			}
			_ = f.Close() //nolint:errcheck
		}
		cmdutil.Printf("doc: wrote %d markdown files under %s\n", len(pages), outDir)
	},
}

// page holds what is needed to render one command's README, keeping rendering pure and
// testable.
type page struct {
	// segs is the path of command names from root, e.g. ["cli","dmsg","cat"]
	// for `skywire cli dmsg cat`. Empty segs == root command page.
	segs []string

	short    string
	long     string
	useLine  string
	example  string
	local    string // LocalFlags().FlagUsages()
	global   string // InheritedFlags().FlagUsages()
	children []childRef

	// capture is set only with --capture and an allowlisted command. captureErr means it
	// failed and render notes it unless --capture-skip-note.
	capture    string
	captureErr string
}

type childRef struct {
	name  string
	short string
}

// path returns the markdown file's path relative to outDir, e.g.
// "cli/dmsg/cat/README.md" or "README.md" for the root.
func (p page) path() string {
	if len(p.segs) == 0 {
		return "README.md"
	}
	return filepath.Join(append(append([]string{}, p.segs...), "README.md")...)
}

// title is the heading for the page: "skywire" or "skywire cli dmsg cat".
func (p page) title() string {
	return strings.Join(append([]string{"skywire"}, p.segs...), " ")
}

// collect walks the tree depth-first, one page per visible command, skipping `completion`
// and `doc` itself (which would recurse).
func collect(cmd *cobra.Command, segs []string, out *[]page) {
	if !cmd.IsAvailableCommand() && cmd.Name() != cmd.Root().Name() {
		return
	}
	if cmd.Name() == "completion" || cmd.Name() == "doc" {
		return
	}

	p := page{
		segs:    append([]string{}, segs...),
		short:   cmd.Short,
		long:    cmd.Long,
		useLine: cmd.UseLine(),
		example: cmd.Example,
		local:   flagUsagesIncludingHidden(cmd.LocalFlags()),
		global:  flagUsagesIncludingHidden(cmd.InheritedFlags()),
	}

	subs := visibleChildren(cmd)
	for _, c := range subs {
		p.children = append(p.children, childRef{name: c.Name(), short: c.Short})
	}

	if captureMode {
		if spec, ok := captureAllowlist[strings.Join(p.segs, " ")]; ok {
			p.capture, p.captureErr = runCapture(spec)
		}
	}

	*out = append(*out, p)

	for _, c := range subs {
		collect(c, append(segs, c.Name()), out)
	}
}

// captureSpec is one allowlisted command run for --capture. It runs os.Args[0], so output
// matches the running binary.
type captureSpec struct {
	argv  []string
	extra []string // optional extras (typically --json or limit flags) — folded into argv at exec
	// maxLines overrides --max-lines for this command. Zero uses the global value.
	maxLines int
}

// captureAllowlist maps cobra paths to args. Only add fast, read-only commands without
// required args, and never `cli config show`, which leaks deployment keys.
var captureAllowlist = map[string]captureSpec{
	// Local visor state — short, single-shot.
	"cli visor info":         {argv: []string{"cli", "visor", "info"}, maxLines: 40},
	"cli visor pk":           {argv: []string{"cli", "visor", "pk"}, maxLines: 4},
	"cli visor ver":          {argv: []string{"cli", "visor", "ver"}, maxLines: 4},
	"cli visor ports":        {argv: []string{"cli", "visor", "ports"}, maxLines: 30},
	"cli visor ip":           {argv: []string{"cli", "visor", "ip"}, maxLines: 8},
	"cli visor dmsg-servers": {argv: []string{"cli", "visor", "dmsg-servers"}, maxLines: 20},
	"cli visor app ls":       {argv: []string{"cli", "visor", "app", "ls"}, maxLines: 20},
	"cli visor ready":        {argv: []string{"cli", "visor", "ready"}, maxLines: 4},
	"cli visor user":         {argv: []string{"cli", "visor", "user"}, maxLines: 4},
	"cli visor proxies":      {argv: []string{"cli", "visor", "proxies"}, maxLines: 30},

	// 30 lines shows the columns without the whole transport table.
	"cli tp":           {argv: []string{"cli", "tp"}, maxLines: 30},
	"cli tp metrics":   {argv: []string{"cli", "tp", "metrics"}, maxLines: 20},
	"cli tp tpd-stats": {argv: []string{"cli", "tp", "tpd-stats"}, maxLines: 40},
	// --metrics is one aggregate row. The default fetches all of TPD and takes about 30s.
	"cli tp uptime":    {argv: []string{"cli", "tp", "uptime", "--metrics"}, maxLines: 20},
	"cli tp net-stats": {argv: []string{"cli", "tp", "net-stats"}, maxLines: 20},

	// Route / route group state.
	"cli route groups": {argv: []string{"cli", "route", "groups"}, maxLines: 30},
	"cli rg ls":        {argv: []string{"cli", "rg", "ls"}, maxLines: 30},

	// DMSG.
	"cli dmsg sessions": {argv: []string{"cli", "dmsg", "sessions"}, maxLines: 30},

	// Discovery layer — fetched from prod each time, so output is
	// network-wide, not local.
	"cli sd":            {argv: []string{"cli", "sd"}, maxLines: 30},
	"cli pv":            {argv: []string{"cli", "pv"}, maxLines: 30},
	"cli ut":            {argv: []string{"cli", "ut"}, maxLines: 30},
	"cli ut sd":         {argv: []string{"cli", "ut", "sd"}, maxLines: 30},
	"cli ut tpd":        {argv: []string{"cli", "ut", "tpd"}, maxLines: 30},
	"cli ut mdisc":      {argv: []string{"cli", "ut", "mdisc"}, maxLines: 30},
	"cli mdisc servers": {argv: []string{"cli", "mdisc", "servers"}, maxLines: 20},

	// App lists / status.
	"cli proxy list":    {argv: []string{"cli", "proxy", "list"}, maxLines: 20},
	"cli proxy status":  {argv: []string{"cli", "proxy", "status"}, maxLines: 10},
	"cli vpn list":      {argv: []string{"cli", "vpn", "list"}, maxLines: 20},
	"cli vpn status":    {argv: []string{"cli", "vpn", "status"}, maxLines: 10},
	"cli skynet status": {argv: []string{"cli", "skynet", "status"}, maxLines: 20},

	// Static reference content (no RPC).
	"cli reward rules": {argv: []string{"cli", "reward", "rules"}, maxLines: 50},
}

// runCapture returns (truncated stdout, errMsg). It runs os.Args[0], else "skywire" from
// PATH (e.g. under `go run`).
func runCapture(spec captureSpec) (string, string) {
	binPath := os.Args[0]
	if !strings.HasSuffix(binPath, "skywire") {
		if p, err := exec.LookPath("skywire"); err == nil {
			binPath = p
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), captureTimeout)
	defer cancel()
	args := append([]string{}, spec.argv...)
	args = append(args, spec.extra...)
	cmd := exec.CommandContext(ctx, binPath, args...) //nolint:gosec // allowlisted args only
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Sprintf("timed out after %s", captureTimeout)
	}
	if err != nil {
		// Trim trailing newlines in stderr — keep the first line as
		// the reason (visor RPC errors are typically one line).
		reason := strings.TrimSpace(stderr.String())
		if reason == "" {
			reason = err.Error()
		}
		if i := strings.IndexByte(reason, '\n'); i > 0 {
			reason = reason[:i]
		}
		return "", reason
	}
	lim := spec.maxLines
	if lim <= 0 {
		lim = maxLines
	}
	return truncateLines(stdout.String(), lim), ""
}

// truncateLines caps output at n lines and marks the cut.
func truncateLines(s string, n int) string {
	if n <= 0 {
		return s
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n... (%d more lines)\n", len(lines)-n)
}

// flagUsageColumn serves flagUsagesIncludingHidden, which also lists Hidden flags that
// FlagUsages skips, since the docs must show every flag.
var flagUsageColumn = regexp.MustCompile(`^ +-.*? {3,}`)

// flagUsagesPlainBool takes the "[=true|false]" that pflag adds to each switch
// out of the usages, and keeps the descriptions in one column.
func flagUsagesPlainBool(usages string) string {
	const suffix = "[=true|false]"
	lines := strings.Split(usages, "\n")
	column := len(flagUsageColumn.FindString(lines[0]))
	spare := column
	for i, line := range lines {
		lines[i] = strings.Replace(line, suffix, strings.Repeat(" ", len(suffix)), 1)
		if len(line) >= column {
			spare = min(spare, column-len(strings.TrimRight(lines[i][:column], " "))-3)
		}
	}
	if spare <= 0 {
		return strings.Join(lines, "\n")
	}
	for i, line := range lines {
		if len(line) >= column {
			lines[i] = line[:column-spare] + line[column:]
		}
	}
	return strings.Join(lines, "\n")
}

func flagUsagesIncludingHidden(fs *pflag.FlagSet) string {
	if fs == nil {
		return ""
	}
	var hidden []*pflag.Flag
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			hidden = append(hidden, f)
			f.Hidden = false
		}
	})
	out := flagUsagesPlainBool(fs.FlagUsages())
	for _, f := range hidden {
		f.Hidden = true
	}
	return out
}

func visibleChildren(cmd *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	for _, c := range cmd.Commands() {
		if !c.IsAvailableCommand() {
			continue
		}
		if c.Name() == "completion" || c.Name() == "doc" {
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b *cobra.Command) int {
		return cmp.Compare(a.Name(), b.Name())
	})
	return out
}

// render writes one page's markdown with no other I/O, so it is testable.
func render(w io.Writer, p page) error {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s\n\n", p.title())

	// Every page but the root links to its parent at ../README.md.
	if len(p.segs) > 0 {
		parentTitle := strings.Join(append([]string{"skywire"}, p.segs[:len(p.segs)-1]...), " ")
		fmt.Fprintf(&b, "[← %s](../README.md)\n\n", parentTitle)
	}

	desc := p.long
	if desc == "" {
		desc = p.short
	}
	if desc != "" {
		desc = sanitize(strings.TrimSpace(desc))
		// Fence Longs with box-drawing or ANSI (preformatted), or markdown reflows them. Plain
		// prose stays unfenced so links render.
		if needsCodeFence(desc) {
			b.WriteString("```\n")
			b.WriteString(desc)
			b.WriteString("\n```\n\n")
		} else {
			b.WriteString(desc)
			b.WriteString("\n\n")
		}
	}

	if p.useLine != "" {
		b.WriteString("## Usage\n\n```\n")
		b.WriteString(sanitize(p.useLine))
		b.WriteString("\n```\n\n")
	}

	if len(p.children) > 0 {
		b.WriteString("## Subcommands\n\n")
		for _, c := range p.children {
			// `name/` resolves to name/README.md on the markdown renderers we care about.
			fmt.Fprintf(&b, "- [%s](%s/README.md) — %s\n", c.name, c.name, sanitize(strings.TrimSpace(c.short)))
		}
		b.WriteString("\n")
	}

	if p.example != "" {
		b.WriteString("## Examples\n\n```\n")
		b.WriteString(sanitize(strings.TrimSpace(p.example)))
		b.WriteString("\n```\n\n")
	}

	if strings.TrimSpace(p.local) != "" {
		b.WriteString("## Flags\n\n```\n")
		b.WriteString(sanitize(strings.TrimRight(p.local, "\n")))
		b.WriteString("\n```\n\n")
	}

	if strings.TrimSpace(p.global) != "" {
		b.WriteString("## Global Flags\n\n```\n")
		b.WriteString(sanitize(strings.TrimRight(p.global, "\n")))
		b.WriteString("\n```\n\n")
	}

	if p.capture != "" {
		b.WriteString("## Sample output\n\n_Captured live from a running visor; output is truncated if it exceeds the per-command sample cap._\n\n```\n")
		b.WriteString(sanitize(strings.TrimRight(p.capture, "\n")))
		b.WriteString("\n```\n\n")
	} else if p.captureErr != "" && !captureSkipNote {
		b.WriteString("## Sample output\n\n_Capture unavailable: ")
		b.WriteString(sanitize(p.captureErr))
		b.WriteString("._\n\n")
	}

	b.WriteString("---\n_Generated by `skywire doc` — do not edit by hand._\n")

	_, err := io.WriteString(w, b.String())
	return err
}

// needsCodeFence reports whether s has box-drawing glyphs or ANSI escapes, which
// markdown renders wrong outside a code block.
func needsCodeFence(s string) bool {
	for _, r := range s {
		// Box Drawing block: U+2500..U+257F.
		if r >= 0x2500 && r <= 0x257F {
			return true
		}
		// ANSI escape (ESC). Any presence is sufficient — the bytes
		// will render as literal escape sequences otherwise.
		if r == 0x1B {
			return true
		}
	}
	return false
}

// ansiRE matches ANSI CSI sequences, stripped because svc Longs colorize JSON and the
// escapes render as garbage.
var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// xpubRE matches HD-wallet extended public keys, so the operator's reward address does
// not leak into the docs.
var xpubRE = regexp.MustCompile(`xpub6[A-HJ-NP-Za-km-z1-9]{100,}`)

// buildInfoReplacements are {needle, placeholder} pairs for this build's buildinfo. Put
// longer needles first when one contains another.
var buildInfoReplacements [][2]string

func initBuildInfoReplacements() {
	bi := buildinfo.Get()
	add := func(needle, placeholder string) {
		if needle == "" || needle == "unknown" {
			return
		}
		buildInfoReplacements = append(buildInfoReplacements, [2]string{needle, placeholder})
	}
	add(bi.Version, "<version>")
	add(bi.Commit, "<commit>")
	add(bi.Date, "<build-date>")
	// Scrub the raw DBIVersion, which the root Long uses. Add it before Version, its
	// substring, or the tail is left behind.
	if dbi := buildinfo.DBIVersion(); dbi != "" && dbi != bi.Version {
		buildInfoReplacements = append([][2]string{{dbi, "<version>"}}, buildInfoReplacements...)
	}
	// Also scrub the trimmed 12-char commit prefix some buildinfo
	// renderers use independently of the full hash.
	if len(bi.Commit) > 12 {
		add(bi.Commit[:12], "<commit>")
	}
	// Collapse "<commit>+dirty" so dev-tree builds give the same output.
	buildInfoReplacements = append(buildInfoReplacements, [2]string{"<commit>+dirty", "<commit>"})
	// Scrub host values (cwd, home dir, username) from flag defaults. Longer needles first,
	// since the home path contains the username.
	if wd, err := os.Getwd(); err == nil && len(wd) > 1 {
		add(wd, "<working-dir>")
	}
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		add(home, "<home>")
	}
	if u, err := user.Current(); err == nil && len(u.Username) > 3 {
		add(u.Username, "<user>")
	}
}

// skycoinGenesisAddr replaces any real xpub, so example output stays valid without
// leaking a key.
const skycoinGenesisAddr = "2jBbGxZRGoQG1mqhPBnXnLTxK6oxsTf8os6"

// sanitize scrubs captured content before writing. Only add to it, since everything
// stripped was unsafe or commit-dependent to publish.
func sanitize(s string) string {
	s = ansiRE.ReplaceAllString(s, "")
	s = xpubRE.ReplaceAllString(s, skycoinGenesisAddr)
	for _, r := range buildInfoReplacements {
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	return s
}
