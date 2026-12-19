// Package shell wires the sh interpreter to an in-memory filesystem
// and a set of built-in applets, forming a self-contained bash-like
// shell that runs anywhere Go runs — including js/wasm, where it backs
// an xterm-go terminal.
package shell

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"os"
	slashpath "path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0magnet/afero"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// Shell is an interpreter bound to a virtual filesystem.
type Shell struct {
	FS     afero.Fs
	Runner *interp.Runner

	// stdin is the shell's own input. A command whose stdin is anything else
	// reads a pipe or a file, not the terminal.
	stdin io.Reader

	// stopJobs cancels the context background jobs run under, which is not
	// any line's: a job started with & outlives its line, as in bash.
	stopJobs context.CancelFunc

	// RawMode, when set by the embedder, toggles raw terminal input:
	// no echo and no newline translation (used by full-screen applets
	// like less).
	RawMode func(on bool)
	// Size, when set, reports the terminal dimensions.
	Size func() (cols, rows int)
	// IsTerminal, when set, reports whether w is the terminal itself rather
	// than a pipe or a file: a program run from the filesystem with its
	// stdout there is given a terminal of its own (exec_js.go).
	IsTerminal func(w io.Writer) bool
	// WakeStdin, when set, makes a Read blocked on the terminal's stdin return
	// with no data. An applet that reads keys on its own goroutine (ssh) calls
	// it when its session ends on its own, rather than waiting for a key.
	WakeStdin func()

	// Exec, when set, is offered any command that is not a built-in applet,
	// before the filesystem is searched. It runs IN THIS PROCESS on the
	// shell's own goroutine, which is the whole reason it exists: a program
	// exec'd from the filesystem on js/wasm is a separate wasm instance (see
	// exec_js.go) and cannot touch the embedder's own state.
	//
	// That is what an embedded shell is usually wanted for. A page that runs
	// websh inside some larger program — an instrument, an editor, a desk —
	// has one thing the shell cannot otherwise reach: the program it is
	// embedded in. This is the door to it, and a command reached through it
	// can be a full-screen one, because RawMode and Size are right here.
	//
	// handled false means "I do not know this command", and the shell carries
	// on to the filesystem and then to "command not found". Applets are tried
	// FIRST and win a name clash, so an embedder cannot quietly replace cd or
	// echo with something else.
	Exec func(ctx context.Context, args []string) (code int, handled bool)

	// OffThread, if set, is asked for each program run from the filesystem on
	// js/wasm, and true runs it in a Worker (bottle's proc.spawnWorker). A Go
	// program works there on any page, a TinyGo one only where the page is
	// cross-origin isolated. A program there cannot hold the page with an
	// endless loop and Ctrl+C ends it, but it has no terminal and no vnet.
	// Nil, or false, runs it on the page thread as before.
	OffThread func(args []string) bool

	// HTTPClient, if set, gives the client a download of rawURL uses, with
	// the shell's environment, so an embedder can honor a proxy the page
	// itself cannot reach (ALL_PROXY to a SOCKS server on bottle's vnet, say).
	// Nil uses http.DefaultClient: the browser's fetch on js/wasm.
	HTTPClient func(rawURL string, env expand.Environ) *http.Client

	// source is whose output the terminal is showing now: "page" (this
	// program's own), "local" (a program launched from the filesystem) or
	// "remote" (a network session). See Source.
	source atomic.Pointer[string]

	parser  *syntax.Parser
	pending strings.Builder // continuation lines of an incomplete input
	// reportJobs is reportJobsSrc parsed once; see ReportJobs.
	reportJobs *syntax.File
	// historyList and historyClear are the line editor's; see UseHistory.
	historyList  func() []string
	historyClear func()
	// exited records what Run found before it reset the runner. See Exited.
	exited bool
	// native is a shell on the OS (NewOS): its files are the machine's, and a
	// command that is not an applet runs as a program.
	native bool

	// TTY, on the OS, is the terminal when the shell's stdin is one: the file
	// it was given, non-blocking so that a read of it can be ended. A program
	// whose input is TTY is handed the terminal itself, blocking (exec_other.go).
	TTY *os.File

	// ps1Start is PS1 as the shell started with it; see PS1.
	ps1Start string

	// clock, sleep, hostname and uname are the sources of date, touch, sleep,
	// hostname and uname, see Options. Nil and empty are the defaults.
	clock            func() time.Time
	sleep            func(ctx context.Context, duration time.Duration) error
	hostname         string
	uname            string
	longListingOwner string
	appletsLeftOut   map[string]bool
	callFirst        func(ctx context.Context, args []string) ([]string, error)
}

// New creates a shell over the given filesystem (nil = fresh in-memory
// fs seeded with a small home directory). extraEnv, "NAME=value" strings,
// overrides or adds to the default environment — an embedder uses it to put a
// toolchain on the PATH, say, or to hand a program its configuration.
func New(vfs afero.Fs, stdin io.Reader, stdout, stderr io.Writer, extraEnv ...string) (*Shell, error) {
	if vfs == nil {
		vfs = afero.NewMemMapFs()
		if err := Seed(vfs); err != nil {
			return nil, err
		}
	}
	return NewWithOptions(Options{
		FS:          vfs,
		Stdin:       stdin,
		Stdout:      stdout,
		Stderr:      stderr,
		Environment: append(append([]string(nil), environmentDefault...), extraEnv...),
	})
}

// environmentDefault is the environment of a shell made by New.
var environmentDefault = []string{
	"HOME=/home/user",
	"USER=user",
	"HOSTNAME=websh",
	"PATH=/bin",
	"SHELL=/bin/websh",
	"TERM=xterm-256color",
	"PS1=$ ",
}

// Options build a shell with NewWithOptions. The zero value of a field keeps
// what New does, so an embedder sets only what it changes. An embedder that
// needs the same output on every run, such as a deterministic executor, sets
// Clock, Sleep, Hostname and Uname, and leaves out the applets that read a
// terminal or the browser.
type Options struct {
	// FS holds the files. Required.
	FS afero.Fs
	// Stdin, Stdout and Stderr are the streams of the shell.
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// Environment is the whole environment, "NAME=value" strings. Empty is
	// the environment of New.
	Environment []string
	// Directory is the starting directory, /home/user when empty.
	Directory string
	// Clock is the time date prints and touch sets, time.Now when nil.
	Clock func() time.Time
	// Sleep waits for sleep, on the wall clock when nil.
	Sleep func(ctx context.Context, duration time.Duration) error
	// Hostname and Uname are what hostname and uname print, websh and
	// "websh wasm" when empty.
	Hostname, Uname string
	// AppletsLeftOut are applet names this shell does not run.
	AppletsLeftOut []string
	// BinStubsSkipped leaves /bin alone, where New writes a file for each
	// applet.
	BinStubsSkipped bool
	// LongListingOwner is the owner and group ls -l prints for every file,
	// with no host user lookup. Empty keeps the lookup of the platform.
	LongListingOwner string
	// CallFirst, when set, sees every simple command before the shell does
	// and may replace its arguments, as interp.CallHandler.
	CallFirst func(ctx context.Context, args []string) ([]string, error)
}

// NewWithOptions creates a shell from options.
func NewWithOptions(options Options) (*Shell, error) {
	s := &Shell{
		FS:               options.FS,
		parser:           syntax.NewParser(),
		clock:            options.Clock,
		sleep:            options.Sleep,
		hostname:         options.Hostname,
		uname:            options.Uname,
		longListingOwner: options.LongListingOwner,
		appletsLeftOut:   map[string]bool{},
		callFirst:        options.CallFirst,
	}
	for _, name := range options.AppletsLeftOut {
		s.appletsLeftOut[name] = true
	}
	env := options.Environment
	if len(env) == 0 {
		env = environmentDefault
	}
	directory := options.Directory
	if directory == "" {
		directory = "/home/user"
	}
	err := s.start(env, options.Stdin, options.Stdout, options.Stderr,
		interp.OpenHandler(s.openHandler),
		interp.StatHandler(s.statHandler),
		interp.ReadDirHandler2(s.readDirHandler),
		interp.AccessHandler(s.accessHandler),
		// The virtual cwd, set as the runner is made. interp.Dir validates
		// against the OS filesystem, and a runner made with no Dir asks the
		// OS for one: in a browser that is process.cwd(), which throws, and
		// under TinyGo a throw out of a JS call is a panic, not an error —
		// every TinyGo build with a shell stopped as it started.
		virtualDir(directory),
	)
	if err != nil {
		return nil, err
	}
	s.platformSetup()
	if options.BinStubsSkipped {
		return s, nil
	}
	if err := s.PopulateBin(); err != nil {
		return nil, err
	}
	return s, nil
}

// start builds the interpreter with what every shell has — the applets and the
// embedder's commands in front of the exec, the interactive job rules — and
// whatever the caller adds. The file handlers are the caller's: a virtual
// filesystem needs its own, and the OS needs the interpreter's.
func (s *Shell) start(env []string, stdin io.Reader, stdout, stderr io.Writer, opts ...interp.RunnerOption) error {
	s.stdin = stdin
	bg, stop := context.WithCancel(context.Background())
	runner, err := interp.New(append([]interp.RunnerOption{
		interp.StdIO(stdin, stdout, stderr),
		interp.Env(expand.ListEnviron(env...)),
		interp.CallHandler(s.callHandler),
		interp.ExecHandlers(s.execHandler),
		interp.Interactive(true),
		// A job started with & keeps running after its line's context is
		// canceled, as the web session does after every line.
		interp.BackgroundContext(bg),
	}, opts...)...)
	if err != nil {
		stop()
		return err
	}
	s.Runner, s.stopJobs = runner, stop
	s.ps1Start = s.Var("PS1")
	return nil
}

// UseHistory gives the history builtin a history list. The interpreter never
// reads input lines itself, so only the line editor above it has one; call this
// with [LineEditor.History] and [LineEditor.ClearHistory] once the editor exists.
func (s *Shell) UseHistory(list func() []string, clear func()) error {
	s.historyList, s.historyClear = list, clear
	return nil
}

// PopulateBin creates a stub file in /bin for every registered applet
// so the command set is discoverable with ls. Call again after
// registering extra applets.
func (s *Shell) PopulateBin() error {
	if s.native {
		return nil // the machine's /bin is not ours to write in
	}
	if err := s.FS.MkdirAll("/bin", 0o755); err != nil {
		return err
	}
	for name, a := range applets {
		if err := afero.WriteFile(s.FS, "/bin/"+name,
			[]byte("websh built-in applet: "+a.help+"\n"), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Seed populates a fresh filesystem with the default home directory.
func Seed(vfs afero.Fs) error {
	dirs := []string{"/home/user", "/tmp", "/etc", "/bin"}
	for _, d := range dirs {
		if err := vfs.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	files := map[string]string{
		"/etc/motd": "welcome to websh — a bash-like shell running entirely in your browser\n",
		"/home/user/readme.md": "# websh\n\n" +
			"This shell is mvdan.cc/sh running in WebAssembly behind an\n" +
			"xterm-go terminal. The filesystem you are\n" +
			"looking at lives in memory.\n\n" +
			"Things to try:\n" +
			"  ls /bin        # every available command lives here\n" +
			"  help           # ...with descriptions\n" +
			"  ls -l /etc\n" +
			"  cat /etc/motd\n" +
			"  echo hello > hi.txt; cat hi.txt\n" +
			"  for i in $(seq 3); do echo line $i; done\n" +
			"  seq 10 | grep 1\n" +
			"  source demo.sh\n",
		"/home/user/demo.sh": "echo \"hello from a shell script!\"\n" +
			"for f in /etc/*; do echo \"found: $f\"; done\n" +
			"x=$((6 * 7))\n" +
			"echo \"the answer is $x\"\n",
	}
	for path, content := range files {
		if err := afero.WriteFile(vfs, path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Dir returns the current working directory.
func (s *Shell) Dir() string { return s.Runner.Dir }

// Pending reports whether the shell is waiting for continuation lines
// of an incomplete statement (e.g. an unterminated for loop).
func (s *Shell) Pending() bool { return s.pending.Len() > 0 }

// CancelPending discards buffered continuation lines (Ctrl+C).
func (s *Shell) CancelPending() { s.pending.Reset() }

// Run feeds one input line to the shell. It returns needMore=true when
// the statement is incomplete and further lines are expected.
func (s *Shell) Run(ctx context.Context, line string) (needMore bool, err error) {
	s.pending.WriteString(line)
	s.pending.WriteString("\n")
	src := s.pending.String()

	file, err := s.parser.Parse(strings.NewReader(src), "websh")
	if err != nil {
		if syntax.IsIncomplete(err) {
			return true, nil
		}
		s.pending.Reset()
		return false, err
	}
	if openHeredoc(file) {
		return true, nil
	}
	s.pending.Reset()
	err = s.Runner.Run(ctx, file)
	// Remembered before the reset, because the reset is what erases it.
	// The runner keeps this only until the next Run, and resetting here
	// — so the shell stays usable whatever the embedder decides to do
	// about the exit — clears it at once. A caller that asked the runner
	// afterwards was always told no, which is why `exit` could not be
	// acted on from outside.
	//
	// A line ended by its context (Ctrl+C) looks to the runner like an exit
	// too. It is not one, and resetting for it threw away the directory,
	// every variable, the options and the background jobs on each Ctrl+C.
	// The runner clears its exit state at the start of every Run anyway.
	s.exited = s.Runner.Exited() && ctx.Err() == nil
	if s.exited {
		// plain `exit` in the top level shell: reset so the terminal
		// session keeps working
		s.Runner.Reset()
	}
	return false, err
}

// reportJobsSrc is what [Shell.ReportJobs] runs. `jobs -n` lists the jobs that
// finished since the last report, which is what bash prints before a prompt.
//
// $? is saved and restored around it because the report is the shell's doing
// and not the user's: running it must not change the status of the command
// they last ran, and every builtin sets one. The status is parked in a
// variable that stays set afterwards, which is the price of driving this from
// outside the interpreter rather than from its own prompt loop.
const reportJobsSrc = "__websh_exit_status=$?; jobs -n; (exit $__websh_exit_status)"

// ReportJobs announces the background jobs that have finished since the last
// call, the way bash does before drawing a prompt. Without it a job that ended
// is never mentioned at all: nothing in the interpreter reports a job unasked.
func (s *Shell) ReportJobs(ctx context.Context) {
	if s.reportJobs == nil {
		file, err := s.parser.Parse(strings.NewReader(reportJobsSrc), "websh")
		if err != nil {
			return
		}
		s.reportJobs = file
	}
	// The report is advisory: a failure to list jobs is not the user's
	// problem and must not interrupt the prompt.
	_ = s.Runner.Run(ctx, s.reportJobs) //nolint:errcheck
}

// Exited reports whether the line just run exited the shell — the
// `exit` builtin, or anything else the interpreter treats that way.
//
// Valid until the next Run, like the runner's own flag it stands in for.
func (s *Shell) Exited() bool { return s.exited }

// resolve makes a path absolute against the interpreter cwd.
func resolve(ctx context.Context, path string) string {
	if slashpath.IsAbs(path) {
		return slashpath.Clean(path)
	}
	return slashpath.Join(interp.HandlerCtx(ctx).Dir, path)
}

// discard is a /dev/null ReadWriteCloser.
type discard struct{}

func (discard) Read(p []byte) (int, error)  { return 0, io.EOF }
func (discard) Write(p []byte) (int, error) { return len(p), nil }
func (discard) Close() error                { return nil }

func (s *Shell) openHandler(ctx context.Context, path string, flag int, perm os.FileMode) (io.ReadWriteCloser, error) {
	if path == "/dev/null" {
		return discard{}, nil
	}
	return s.FS.OpenFile(resolve(ctx, path), flag, perm)
}

func (s *Shell) statHandler(ctx context.Context, name string, followSymlinks bool) (fs.FileInfo, error) {
	return s.FS.Stat(resolve(ctx, name))
}

func (s *Shell) accessHandler(ctx context.Context, path string, mode interp.AccessMode) error {
	// the virtual filesystem has no permission model: anything that
	// exists is accessible
	_, err := s.FS.Stat(resolve(ctx, path))
	return err
}

func (s *Shell) readDirHandler(ctx context.Context, path string) ([]fs.DirEntry, error) {
	infos, err := afero.ReadDir(s.FS, resolve(ctx, path))
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, len(infos))
	for i, info := range infos {
		entries[i] = fs.FileInfoToDirEntry(info)
	}
	return entries, nil
}

// callHandler rewrites command names that collide with interpreter
// builtins that interp recognizes but does not implement (bash's
// `help`), so our applets can take over.
func (s *Shell) callHandler(ctx context.Context, args []string) ([]string, error) {
	if s.callFirst != nil {
		var err error
		if args, err = s.callFirst(ctx, args); err != nil {
			return args, err
		}
	}
	if len(args) > 0 && args[0] == "help" {
		args = append([]string{"websh-help"}, args[1:]...)
	}
	if len(args) > 0 {
		args = standInRename(args)
	}
	return args, nil
}

// execHandler dispatches commands to applets instead of the OS.
func (s *Shell) execHandler(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		if run, ok := standIns[strings.TrimPrefix(args[0], standInPrefix)]; ok && strings.HasPrefix(args[0], standInPrefix) {
			hc := interp.HandlerCtx(ctx)
			if code := run(ctx, s, &hc, args[1:]); code != 0 {
				return interp.ExitStatus(code)
			}
			return nil
		}
		if applet, ok := s.runsApplet(interp.HandlerCtx(ctx), args[0]); ok {
			hc := interp.HandlerCtx(ctx)
			code := applet.run(ctx, s, &hc, args[1:])
			if code != 0 {
				// A shell exit status is a single byte. Clamp instead of
				// letting an out-of-range applet return wrap around — 256
				// would otherwise be reported to the caller as success.
				if code < 0 || code > 255 {
					code = 1
				}
				return interp.ExitStatus(code)
			}
			return nil
		}
		// The embedder's own commands, in this process. See Shell.Exec.
		if s.Exec != nil {
			// With the shell in it, so a full-screen command can find its own
			// terminal rather than the embedder's memory of one. See shellctx.go.
			if code, handled := s.Exec(WithShell(ctx, s), args); handled {
				if code < 0 || code > 255 {
					code = 1
				}
				if code != 0 {
					return interp.ExitStatus(code)
				}
				return nil
			}
		}
		// On the OS, a program, with the terminal itself when that is where
		// its input comes from (exec_other.go).
		if s.native {
			return s.execProgram(ctx, args, next)
		}
		// Not a built-in applet: try to exec it as a program on the
		// filesystem. On js/wasm this spawns a wasm binary as a child process
		// via bottle's proc layer (see exec_js.go); elsewhere it is a no-op and
		// falls through to "command not found".
		if code, handled := s.execExternal(ctx, args); handled {
			if code < 0 || code > 255 {
				code = 1
			}
			if code != 0 {
				return interp.ExitStatus(code)
			}
			return nil
		}
		fprintf(interp.HandlerCtx(ctx).Stderr, "websh: %s: command not found\n", args[0])
		return interp.ExitStatus(127)
	}
}

// openHeredoc reports a heredoc whose closing word has not been typed yet.
// The parser now ends such a heredoc at EOF instead of reporting the input
// as incomplete, so the missing ClosePos is what says more lines are coming.
func openHeredoc(f *syntax.File) bool {
	open := false
	syntax.Walk(f, func(n syntax.Node) bool {
		if r, ok := n.(*syntax.Redirect); ok && (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && !r.ClosePos.IsValid() {
			open = true
		}
		return !open
	})
	return open
}

// Source is whose output the terminal is showing now: "page" — the program
// this shell is part of, and its applets — unless a command says otherwise
// with WithSource. A host decides by it what a request in that output may do
// (PROTOCOL.md, Trust).
func (s *Shell) Source() string {
	if p := s.source.Load(); p != nil {
		return *p
	}
	return "page"
}

// WithSource marks the output from now on as src, until the returned func
// puts back what it was: a program launched from the filesystem is "local",
// a network session "remote".
func (s *Shell) WithSource(src string) (restore func()) {
	old := s.source.Swap(&src)
	return func() { s.source.Store(old) }
}

// virtualDir sets the runner's working directory without asking the OS
// filesystem about it, as interp.Dir does.
func virtualDir(dir string) interp.RunnerOption {
	return func(r *interp.Runner) error {
		r.Dir = dir
		return nil
	}
}

// StopJobs ends the background jobs, disowned ones too, and waits for them.
// They outlive the lines that started them, so a shell going away must end
// them; no job can be started after.
func (s *Shell) StopJobs() {
	if s.stopJobs != nil {
		s.stopJobs()
	}
	s.Runner.WaitBackground()
}
