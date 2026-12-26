// Package doc cmd/skywire/commands/doc/doc.go c4-vis-cli
// subcommand that walks the cobra tree rooted at the umbrella `skywire`
// binary and emits one markdown page per command under docs/skywire/
// mirroring the cobra command hierarchy.
//
// Why this exists: the cmd/{skywire,skywire-cli,skycoin-skywire,svc,
// dmsg}/README.md files used to be hand-maintained. They drifted, they
// leaked the build-host's reward address, and they triplicated each
// other (skywire and skycoin-skywire each re-embedded the full cli
// subtree). This generator replaces all of that with a single source-
// of-truth: the live cobra tree.
//
// Output shape:
//
//	docs/skywire/README.md                  — `skywire` help
//	docs/skywire/cli/README.md              — `skywire cli` help + links to children
//	docs/skywire/cli/dmsg/README.md         — `skywire cli dmsg` help + links
//	docs/skywire/cli/dmsg/cat/README.md     — `skywire cli dmsg cat` help
//	docs/skywire/cli/dmsg/cat/listen/README.md
//
// Each page links upward to its parent and downward to its children, so
// readers can navigate the tree without an external index.
//
// Sanitization: see sanitize() below — replaces any xpub-prefixed
// extended key with the Skycoin genesis address. The all-zeros
// cipher.SecKey sentinel is left untouched (it's the literal default
// rendered for SecKey flags and conveys "no key supplied" semantics).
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

// RootCmd is mounted by cmd/skywire/commands/root.go. Hidden — users
// who run `make generate` (or who know the command exists) will see it
// in --help with `--all` flag, but it's not part of the published CLI.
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
		// Compute what to scrub from the running binary's buildinfo
		// (version, commit, build date). sanitize() walks this list per
		// string. Done at Run time, not init, so a future test can
		// override via go test -ldflags.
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

// page captures everything needed to render one command's README. We
// snapshot the parts of cobra.Command we want at collection time so the
// render step is pure-string and trivially testable.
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

	// capture is populated only when --capture is set AND segs match an
	// entry in captureAllowlist. captureErr non-empty means we tried and
	// failed (e.g., visor unreachable) — render embeds the explanatory
	// note unless --capture-skip-note suppresses it.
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

// collect walks the cobra tree depth-first, recording one page per
// non-hidden command. Skips the `completion` command (always emitted by
// cobra, never doc-worthy) and the `doc` command itself (would recurse
// the page being generated for it).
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

// captureSpec describes one allowlisted command we'll run when
// --capture is set. argv is everything AFTER the binary path; the
// generator invokes `os.Args[0]` (whichever skywire it was launched as)
// so the capture matches the running binary, not whatever's on PATH.
type captureSpec struct {
	argv  []string
	extra []string // optional extras (typically --json or limit flags) — folded into argv at exec
	// maxLines overrides the global --max-lines for this command. Use
	// it for commands whose output is rich enough to want a deeper
	// sample (e.g. `cli tp` showing the transport table) or shallow
	// enough that a small cap reads naturally (e.g. `cli visor ver`).
	// Zero falls back to the global --max-lines.
	maxLines int
}

// captureAllowlist maps "cli dmsg sessions" (the space-joined cobra
// path under the root) to the args we pass to the binary. Keep this
// conservative: only commands that print state, take no required args,
// and complete quickly. State-changing commands (config gen, route
// add, etc.) are NEVER in this list.
//
// `cli config show` is deliberately NOT in this list — it would emit
// the local visor's config including dmsgpty whitelists and
// hypervisor PKs that could be deployment-specific.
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

	// Transports — the local visor's transport table is the showcase
	// example for `cli tp`. 30 lines covers ~25 transports + header,
	// enough to make the columns / types obvious without dumping the
	// whole production-server table (700+ rows on the deployment
	// visor).
	"cli tp":           {argv: []string{"cli", "tp"}, maxLines: 30},
	"cli tp metrics":   {argv: []string{"cli", "tp", "metrics"}, maxLines: 20},
	"cli tp tpd-stats": {argv: []string{"cli", "tp", "tpd-stats"}, maxLines: 40},
	// --metrics: aggregate only (1 row), instead of the default which
	// fetches every transport from TPD and runs into ~30s+ on a
	// production-scale deployment.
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

// runCapture invokes the spec and returns (stdout-truncated, errMsg).
// errMsg is empty on success; otherwise it's a short reason — used by
// render to embed an explanatory note instead of fake output. We use
// os.Args[0] so the capture matches the running binary; falls back to
// PATH lookup of "skywire" if argv[0] is something else (e.g., during
// `go run`).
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

// truncateLines caps captured output at n lines. When truncation
// happens the cut is marked so readers know they're seeing a slice
// rather than the full state.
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

// visibleChildren returns the subcommands we want to document, sorted
// for determinism. Mirrors collect's skip rules so the rendered
// "Subcommands:" list matches what actually gets generated.
// flagUsagesIncludingHidden returns the same output as
// pflag.FlagSet.FlagUsages() but does NOT skip flags marked Hidden.
// Several skywire commands (notably `skywire visor` and `skywire cli
// config gen`) mark most of their flags hidden by default and only
// expose them when the operator passes `--all` — so the plain
// `--help` output is a usability filter, not a complete reference.
// The docs are a reference, not a CLI session, and must show
// everything; this helper flips the Hidden bit while we render, then
// restores it so the rest of the command still behaves correctly.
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

// render writes the markdown for one page. Pure string output — no I/O
// other than the writer — so it can be unit-tested by feeding a
// hand-built page through it.
func render(w io.Writer, p page) error {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s\n\n", p.title())

	// Breadcrumb back to the parent. The root page has no breadcrumb;
	// every other page links to ../README.md (since each command lives
	// in its own dir).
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
		// Long descriptions that contain Unicode box-drawing or ANSI
		// color escapes are preformatted text (calvin.AsciiFont banners,
		// colorized example JSON from svc command Longs, etc.) and only
		// render correctly inside a code fence — without it, markdown
		// renderers reflow whitespace and the banner collapses or the
		// example JSON loses its alignment. Detect either marker and
		// fence the whole block. Plain-prose Longs (most CLI commands)
		// pass through unfenced so links and emphasis still render.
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
			// Link to the child's directory (which contains README.md).
			// `name/` resolves to `name/README.md` on every markdown
			// renderer we care about (GitHub, gitiles, mkdocs, etc.).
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

// needsCodeFence returns true if s contains characters that markdown
// will not render correctly outside of a code block: Unicode box-
// drawing glyphs (the calvin.AsciiFont banners every cobra root and
// some subcommands prepend to their Long) or ANSI color escapes (the
// svc command Longs colorize their example JSON with tidwall/pretty
// at init time, and those bytes survive into the Long string we
// capture from cobra).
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

// ansiRE matches ANSI CSI sequences (ESC '[' params 'm' — Select
// Graphic Rendition, used for terminal colors). The svc command
// Longs colorize their example JSON via tidwall/pretty at init time,
// and we capture those Long strings byte-for-byte from cobra — the
// escape sequences would render as literal "^[[1m{^[[0m" garbage in
// any markdown viewer. We strip them so the underlying text is
// readable; the loss of color is fine in a plain-text doc.
var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// xpubRE matches Skycoin/HD-wallet extended public keys. Skywire's
// reward command prints whatever the operator has configured, so a
// generator running on an operator's box would otherwise leak their
// reward address into the docs (which is exactly what happened with
// cmd/skywire-cli/README.md before this generator existed).
var xpubRE = regexp.MustCompile(`xpub6[A-HJ-NP-Za-km-z1-9]{100,}`)

// buildInfoReplacements is the per-build set of literal strings to
// scrub. Computed once at Run-time from the running binary's buildinfo
// so we only replace what THIS build emits — stable example values
// hardcoded in source (like svc service-discovery's `"version": "v1.3.29"`
// or its `"started_at": "2024-01-15T10:00:00Z"`) are left alone because
// they don't equal the current buildinfo values.
//
// Each entry is {needle, placeholder}. Order matters when one needle is
// a substring of another — longer / more-specific patterns must come
// first, otherwise the shorter match consumes the bytes the longer one
// would have matched.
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
	// DBIVersion is the RAW debug.BuildInfo.Main.Version with its full
	// "vX.Y.Z-N.<14-digit-ts>-<commit>+dirty" form intact (the parsed
	// form in Version() strips ts/commit). The umbrella root command's
	// Long uses DBIVersion directly, so without scrubbing the raw form
	// the root README.md leaks the full versioned string. Order matters
	// here — DBIVersion is a superset of Version, so add it FIRST so a
	// substring match doesn't replace the prefix early and leave the
	// tail behind.
	if dbi := buildinfo.DBIVersion(); dbi != "" && dbi != bi.Version {
		buildInfoReplacements = append([][2]string{{dbi, "<version>"}}, buildInfoReplacements...)
	}
	// Also scrub the trimmed 12-char commit prefix some buildinfo
	// renderers use independently of the full hash.
	if len(bi.Commit) > 12 {
		add(bi.Commit[:12], "<commit>")
	}
	// A dev-tree build carries a "+dirty" suffix in version-derived
	// strings (e.g. HTTP user-agent flag defaults). After the commit
	// replacements above it survives as "<commit>+dirty"; collapse it
	// so the published default doesn't depend on the generator's tree
	// state. No-op on a clean build.
	buildInfoReplacements = append(buildInfoReplacements, [2]string{"<commit>+dirty", "<commit>"})
	// Host-identity scrubbing: several flag defaults are computed from
	// the generating machine's environment (os.Getwd for reward/login
	// data dirs, os.UserHomeDir for user-space paths, the OS username
	// for `rewards systemd --user`). Replace them with stable
	// placeholders so the generated pages don't leak — and don't churn
	// with — whoever ran `make doc-gen` last. Longer needles first so
	// the home-dir path (which contains the username) is consumed
	// before the bare username.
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

// skycoinGenesisAddr is the well-known address of the first Skycoin
// block. We substitute it for any real xpub the generator encounters so
// example output stays valid (the reward command needs SOME address-
// shaped string in its output) without leaking the build host's key.
const skycoinGenesisAddr = "2jBbGxZRGoQG1mqhPBnXnLTxK6oxsTf8os6"

// sanitize is applied to every piece of captured/embedded command
// content before it's written to disk. Keep this monotonically additive
// — anything we strip here was unsafe or commit-dependent to publish at
// least once.
func sanitize(s string) string {
	s = ansiRE.ReplaceAllString(s, "")
	s = xpubRE.ReplaceAllString(s, skycoinGenesisAddr)
	for _, r := range buildInfoReplacements {
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	return s
}
