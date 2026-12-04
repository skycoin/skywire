package shell

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	slashpath "path"
	"sort"
	"strconv"
	"strings"
	"time"

	humanize "github.com/dustin/go-humanize"

	"github.com/0magnet/afero"
	"github.com/u-root/u-root/pkg/ls"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
)

// applet is a built-in utility. run returns the exit code.
type applet struct {
	help string
	run  func(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int
}

var applets map[string]applet

// registered in init to avoid an initialization cycle through help
func init() {
	applets = map[string]applet{
		"ls":       {"list directory contents (-l long, -a all)", runLs},
		"cat":      {"concatenate files to stdout", runCat},
		"mkdir":    {"create directories (-p parents)", runMkdir},
		"rmdir":    {"remove empty directories", runRmdir},
		"rm":       {"remove files (-r recursive, -f force)", runRm},
		"cp":       {"copy files (-r recursive)", runCp},
		"mv":       {"move/rename files", runMv},
		"touch":    {"create files / update timestamps", runTouch},
		"head":     {"first lines of files (-n count)", textApplet("head", commandHead)},
		"tail":     {"last lines of files (-n count)", textApplet("tail", commandTail)},
		"wc":       {"count lines, words, bytes (-l -w -c)", textApplet("wc", commandWordCount)},
		"grep":     {"search with regexps (-i -v -n -c)", textApplet("grep", commandGrep)},
		"seq":      {"print number sequences", runSeq},
		"sort":     {"sort lines (-r reverse, -n numeric)", textApplet("sort", commandSort)},
		"uniq":     {"filter repeated lines (-c count)", textApplet("uniq", commandUnique)},
		"tree":     {"directory tree", runTree},
		"basename": {"strip directory from path", textApplet("basename", commandBasename)},
		"dirname":  {"strip filename from path", runDirname},
		"date":     {"print the current time", textApplet("date", commandDate)},
		"sleep":    {"delay for N seconds", runSleep},
		"clear":    {"clear the terminal", runClear},
		"env":      {"print the environment", runEnv},
		"which":    {"locate a command", runWhich},
		"uname":    {"system information", runUname},
		"hostname": {"print the hostname", runHostname},
		"help":     {"list available commands", runHelp},
		"tee":      {"copy stdin to stdout and files (-a append)", runTee},
		"sh":       {"run a script in a subshell (sh -c script, sh file)", runSh},
		"bash":     {"run a script in a subshell (bash -c script, bash file)", runSh},
	}

	// callHandler renames help to websh-help so that interp's own `help`
	// builtin — which it recognizes and does not implement — does not swallow
	// it first. The rename has to resolve to something on the way back out,
	// or the command it was protecting is the one command that never runs.
	// It is not in AppletNames: `help` is what a person types, and listing
	// both would be listing the workaround.
	applets["websh-help"] = applets["help"]
}

// AppletNames returns the registered applet names, sorted.
func AppletNames() []string {
	names := make([]string, 0, len(applets))
	for name := range applets {
		// websh-help is the alias callHandler renames help to, not a command
		// anybody types. Listing it would be listing the workaround.
		if name == "websh-help" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// RegisterApplet adds (or replaces) an applet — used by embedders to
// expose environment-specific commands.
func RegisterApplet(name, help string, run func(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int) {
	applets[name] = applet{help, run}
	ownApplets[name] = true
}

// ownApplets are websh's own commands rather than stand-ins for a system's:
// on the OS (NewOS) they run even where a program of the same name is on the
// PATH. Every other applet stands in for a tool a page has no other way to
// have, and on the OS the machine's own tool wins, with the applet kept for
// where the machine has none. An embedder's applets (RegisterApplet) are its
// own by definition.
var ownApplets = map[string]bool{
	"edit": true, "imgcat": true, "help": true, "websh-help": true, "which": true,
}

// runsApplet reports whether the command named name0 is the applet of that
// name, and returns it. In a page every applet name is; on the OS a path is a
// program, and a stand-in applet gives way to the program of its name on the
// PATH.
func (s *Shell) runsApplet(hc interp.HandlerContext, name0 string) (applet, bool) {
	a, ok := applets[slashpath.Base(name0)]
	if s.appletsLeftOut[slashpath.Base(name0)] {
		return a, false
	}
	if !ok || !s.native {
		return a, ok
	}
	if strings.Contains(name0, "/") {
		return a, false
	}
	if ownApplets[name0] {
		return a, true
	}
	_, err := interp.LookPathDir(hc.Dir, hc.Env, name0)
	return a, err != nil
}

func fail(hc *interp.HandlerContext, name string, err error) int {
	fprintf(hc.Stderr, "%s: %v\n", name, err)
	return 1
}

// parseFlags splits leading -x flags from args (combined -abc allowed).
func parseFlags(args []string) (flags map[byte]bool, rest []string) {
	flags = map[byte]bool{}
	for i, a := range args {
		if len(a) > 1 && a[0] == '-' && a != "--" {
			// Flags are single ASCII letters. Iterate bytes rather than
			// runes so that a multi-byte rune cannot be truncated into a
			// byte that reads as some unrelated flag.
			for j := 1; j < len(a); j++ {
				flags[a[j]] = true
			}
			continue
		}
		if a == "--" {
			return flags, args[i+1:]
		}
		return flags, args[i:]
	}
	return flags, nil
}

func resolveArg(hc *interp.HandlerContext, path string) string {
	if slashpath.IsAbs(path) {
		return slashpath.Clean(path)
	}
	return slashpath.Join(hc.Dir, path)
}

func runLs(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	flags, rest := parseFlags(args)
	if len(rest) == 0 {
		rest = []string{"."}
	}
	var stringer ls.Stringer = ls.NameStringer{}
	if flags['l'] {
		stringer = unknownOwner{
			LongStringer: ls.LongStringer{Human: flags['h'], Name: ls.NameStringer{}},
			fixed:        longListingFixed{owner: s.Var("USER"), human: flags['h']},
		}
		if s.longListingOwner != "" {
			stringer = longListingFixed{owner: s.longListingOwner, human: flags['h']}
		}
	}
	code := 0
	for _, arg := range rest {
		path := resolveArg(hc, arg)
		info, err := s.FS.Stat(path)
		if err != nil {
			code = fail(hc, "ls", err)
			continue
		}
		if !info.IsDir() {
			fprintln(hc.Stdout, stringer.FileString(ls.FromOSFileInfo(path, info)))
			continue
		}
		infos, err := afero.ReadDir(s.FS, path)
		if err != nil {
			code = fail(hc, "ls", err)
			continue
		}
		if len(rest) > 1 {
			fprintf(hc.Stdout, "%s:\n", arg)
		}
		for _, fi := range infos {
			if !flags['a'] && strings.HasPrefix(fi.Name(), ".") {
				continue
			}
			name := stringer.FileString(ls.FromOSFileInfo(slashpath.Join(path, fi.Name()), fi))
			if fi.IsDir() && !flags['l'] {
				name += "/"
			}
			fprintln(hc.Stdout, name)
		}
	}
	return code
}

func runCat(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	if len(rest) == 0 {
		if _, err := io.Copy(hc.Stdout, hc.Stdin); err != nil {
			return fail(hc, "cat", err)
		}
		return 0
	}
	for _, arg := range rest {
		f, err := s.FS.Open(resolveArg(hc, arg))
		if err != nil {
			return fail(hc, "cat", err)
		}
		_, err = io.Copy(hc.Stdout, f)
		closeRead(f)
		if err != nil {
			return fail(hc, "cat", err)
		}
	}
	return 0
}

func runMkdir(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	flags, rest := parseFlags(args)
	if len(rest) == 0 {
		fprintln(hc.Stderr, "mkdir: missing operand")
		return 1
	}
	for _, arg := range rest {
		path := resolveArg(hc, arg)
		var err error
		if flags['p'] {
			err = s.FS.MkdirAll(path, 0o755)
		} else {
			err = s.FS.Mkdir(path, 0o755)
		}
		if err != nil {
			return fail(hc, "mkdir", err)
		}
	}
	return 0
}

func runRmdir(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	for _, arg := range rest {
		path := resolveArg(hc, arg)
		infos, err := afero.ReadDir(s.FS, path)
		if err != nil {
			return fail(hc, "rmdir", err)
		}
		if len(infos) > 0 {
			fprintf(hc.Stderr, "rmdir: %s: directory not empty\n", arg)
			return 1
		}
		if err := s.FS.Remove(path); err != nil {
			return fail(hc, "rmdir", err)
		}
	}
	return 0
}

func runRm(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	flags, rest := parseFlags(args)
	if len(rest) == 0 {
		fprintln(hc.Stderr, "rm: missing operand")
		return 1
	}
	for _, arg := range rest {
		path := resolveArg(hc, arg)
		info, err := s.FS.Stat(path)
		if err != nil {
			if flags['f'] {
				continue
			}
			return fail(hc, "rm", err)
		}
		if info.IsDir() && !flags['r'] {
			fprintf(hc.Stderr, "rm: %s: is a directory\n", arg)
			return 1
		}
		if err := s.FS.RemoveAll(path); err != nil && !flags['f'] {
			return fail(hc, "rm", err)
		}
	}
	return 0
}

func copyFile(s *Shell, src, dst string) error {
	in, err := s.FS.Open(src)
	if err != nil {
		return err
	}
	defer closeRead(in)
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := s.FS.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		closeRead(out) // the copy error is the one worth reporting
		return err
	}
	// Closing a file that was written to can still fail, and that failure
	// means the copy did not land — so it is returned rather than dropped.
	return out.Close()
}

func copyAny(s *Shell, src, dst string, recursive bool) error {
	info, err := s.FS.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		// copying into a directory keeps the base name
		if di, err := s.FS.Stat(dst); err == nil && di.IsDir() {
			dst = slashpath.Join(dst, slashpath.Base(src))
		}
		return copyFile(s, src, dst)
	}
	if !recursive {
		return fmt.Errorf("%s is a directory (use -r)", src)
	}
	if err := s.FS.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	infos, err := afero.ReadDir(s.FS, src)
	if err != nil {
		return err
	}
	for _, fi := range infos {
		if err := copyAny(s, slashpath.Join(src, fi.Name()), slashpath.Join(dst, fi.Name()), true); err != nil {
			return err
		}
	}
	return nil
}

func runCp(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	flags, rest := parseFlags(args)
	if len(rest) < 2 {
		fprintln(hc.Stderr, "cp: missing operand")
		return 1
	}
	dst := resolveArg(hc, rest[len(rest)-1])
	for _, arg := range rest[:len(rest)-1] {
		if err := copyAny(s, resolveArg(hc, arg), dst, flags['r']); err != nil {
			return fail(hc, "cp", err)
		}
	}
	return 0
}

func runMv(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	if len(rest) < 2 {
		fprintln(hc.Stderr, "mv: missing operand")
		return 1
	}
	dst := resolveArg(hc, rest[len(rest)-1])
	for _, arg := range rest[:len(rest)-1] {
		src := resolveArg(hc, arg)
		target := dst
		if di, err := s.FS.Stat(dst); err == nil && di.IsDir() {
			target = slashpath.Join(dst, slashpath.Base(src))
		}
		if err := s.FS.Rename(src, target); err != nil {
			return fail(hc, "mv", err)
		}
	}
	return 0
}

func runTouch(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	now := s.now()
	for _, arg := range rest {
		path := resolveArg(hc, arg)
		if _, err := s.FS.Stat(path); err != nil {
			f, err := s.FS.Create(path)
			if err != nil {
				return fail(hc, "touch", err)
			}
			if err := f.Close(); err != nil {
				return fail(hc, "touch", err)
			}
			continue
		}
		if err := s.FS.Chtimes(path, now, now); err != nil {
			return fail(hc, "touch", err)
		}
	}
	return 0
}

func readLines(s *Shell, hc *interp.HandlerContext, args []string) ([]string, error) {
	var data []byte
	if len(args) == 0 {
		var err error
		data, err = io.ReadAll(hc.Stdin)
		if err != nil {
			return nil, err
		}
	} else {
		for _, arg := range args {
			b, err := afero.ReadFile(s.FS, resolveArg(hc, arg))
			if err != nil {
				return nil, err
			}
			data = append(data, b...)
		}
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil, nil
	}
	return lines, nil
}

func runSeq(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	first, incr, last := 1, 1, 1
	var err error
	switch len(rest) {
	case 1:
		last, err = strconv.Atoi(rest[0])
	case 2:
		first, err = strconv.Atoi(rest[0])
		if err == nil {
			last, err = strconv.Atoi(rest[1])
		}
	case 3:
		first, err = strconv.Atoi(rest[0])
		if err == nil {
			incr, err = strconv.Atoi(rest[1])
		}
		if err == nil {
			last, err = strconv.Atoi(rest[2])
		}
	default:
		fprintln(hc.Stderr, "usage: seq [first [incr]] last")
		return 1
	}
	if err != nil || incr == 0 {
		fprintln(hc.Stderr, "seq: invalid arguments")
		return 1
	}
	for i := first; (incr > 0 && i <= last) || (incr < 0 && i >= last); i += incr {
		fprintln(hc.Stdout, i)
	}
	return 0
}

func runTree(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	_, rest := parseFlags(args)
	root := "."
	if len(rest) > 0 {
		root = rest[0]
	}
	path := resolveArg(hc, root)
	fprintln(hc.Stdout, root)
	var walk func(dir, prefix string) error
	walk = func(dir, prefix string) error {
		infos, err := afero.ReadDir(s.FS, dir)
		if err != nil {
			return err
		}
		for i, fi := range infos {
			connector, childPrefix := "├── ", "│   "
			if i == len(infos)-1 {
				connector, childPrefix = "└── ", "    "
			}
			fprintln(hc.Stdout, prefix+connector+fi.Name())
			if fi.IsDir() {
				if err := walk(slashpath.Join(dir, fi.Name()), prefix+childPrefix); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(path, ""); err != nil {
		return fail(hc, "tree", err)
	}
	return 0
}

func runDirname(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	if len(args) == 0 {
		fprintln(hc.Stderr, "dirname: missing operand")
		return 1
	}
	fprintln(hc.Stdout, slashpath.Dir(args[0]))
	return 0
}

func runSleep(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	if len(args) == 0 {
		fprintln(hc.Stderr, "sleep: missing operand")
		return 1
	}
	secs, err := strconv.ParseFloat(args[0], 64)
	if err != nil {
		return fail(hc, "sleep", err)
	}
	if s.sleep != nil {
		if err := s.sleep(ctx, time.Duration(secs*float64(time.Second))); err != nil {
			return 130
		}
		return 0
	}
	select {
	case <-time.After(time.Duration(secs * float64(time.Second))):
		return 0
	case <-ctx.Done():
		return 130
	}
}

func runClear(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	fprint(hc.Stdout, "\x1b[2J\x1b[H")
	return 0
}

func runEnv(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	var lines []string
	hc.Env.Each(func(name string, vr expand.Variable) bool {
		if vr.Exported && vr.IsSet() {
			lines = append(lines, name+"="+vr.String())
		}
		return true
	})
	sort.Strings(lines)
	for _, line := range lines {
		fprintln(hc.Stdout, line)
	}
	return 0
}

func runWhich(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	code := 0
	for _, arg := range args {
		_, isApplet := s.runsApplet(*hc, arg)
		switch {
		case isApplet && s.native:
			// What runs is the applet, which has no file on this machine.
			fprintf(hc.Stdout, "%s: websh applet\n", arg)
		case isApplet:
			fprintf(hc.Stdout, "/bin/%s\n", arg)
		default:
			if s.native {
				if path, err := interp.LookPathDir(hc.Dir, hc.Env, arg); err == nil {
					fprintln(hc.Stdout, path)
					continue
				}
			} else if path := s.programLookPath(hc, arg); path != "" {
				// A program on the PATH: a wasm file, or an installed link.
				fprintln(hc.Stdout, path)
				continue
			}
			fprintf(hc.Stderr, "which: %s not found\n", arg)
			code = 1
		}
	}
	return code
}

func runUname(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	if s.uname != "" {
		fprintln(hc.Stdout, s.uname)
		return 0
	}
	fprintln(hc.Stdout, "websh wasm")
	return 0
}

func runHostname(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	if s.hostname != "" {
		fprintln(hc.Stdout, s.hostname)
		return 0
	}
	fprintln(hc.Stdout, "websh")
	return 0
}

func runHelp(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	names := make([]string, 0, len(applets))
	for name := range applets {
		if s.appletsLeftOut[name] {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	fprintln(hc.Stdout, "websh applets:")
	for _, name := range names {
		fprintf(hc.Stdout, "  %-10s %s\n", name, applets[name].help)
	}
	fprintln(hc.Stdout, "plus the shell builtins: cd pwd echo printf read exit export unset source test [ ...")
	fprintln(hc.Stdout, "for those, bash-style: \x1b[1mbuiltin help\x1b[0m  (or \x1b[1mbuiltin help cd\x1b[0m for one)")
	return 0
}

// now is the time of the clock of Options, the wall clock without one.
func (s *Shell) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// unknownOwner lists a file with no owner as the shell's user. In the browser
// an in-memory file has none, and u-root marks that with uid MaxUint32.
type unknownOwner struct {
	ls.LongStringer
	fixed longListingFixed
}

// FileString implements ls.Stringer.
func (u unknownOwner) FileString(fi ls.FileInfo) string {
	if fi.UID == math.MaxUint32 && u.fixed.owner != "" {
		return u.fixed.FileString(fi)
	}
	return u.LongStringer.FileString(fi)
}

// longListingFixed is ls -l with one owner and group for every file and the
// modification time in UTC, so the listing reads nothing of the host.
type longListingFixed struct {
	owner string
	human bool
}

// FileString formats fi as the ls -l line of u-root's ls.LongStringer.
func (listing longListingFixed) FileString(fi ls.FileInfo) string {
	size := strconv.FormatInt(fi.Size, 10)
	if listing.human {
		size = humanize.Bytes(uint64(max(fi.Size, 0)))
	}
	return strings.Join([]string{fi.Mode.String(), listing.owner, listing.owner, size, fi.MTime.UTC().Format("Jan _2 15:04"), fi.Name}, "\t")
}
