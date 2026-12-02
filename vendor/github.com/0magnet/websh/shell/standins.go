package shell

import (
	"context"
	slashpath "path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/0magnet/afero"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// The interpreter answers "unsupported builtin" for compgen and history, so
// callHandler renames them to these and execHandler runs them.
const standInPrefix = "websh-builtin-"

var standIns = map[string]func(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) uint8{
	"compgen": runCompgen,
	"history": runHistory,
}

// compgenAliasesFlag carries the output of the alias builtin into runCompgen,
// as the interpreter keeps its aliases to itself.
const compgenAliasesFlag = "--websh-aliases"

// standInRename rewrites a builtin the interpreter does not have into one it
// does or into a stand-in. It returns args unchanged for anything else.
func standInRename(args []string) []string {
	if len(args) > 1 && (args[0] == "builtin" || args[0] == "command") {
		switch args[1] {
		case "compgen", "history", "fg", "bg", "logout":
			args = args[1:]
		}
	}
	switch args[0] {
	case "fg":
		// Nothing is ever stopped, so bringing a job to the foreground is
		// waiting for it.
		spec := "%+"
		if len(args) > 1 {
			spec = args[1]
		}
		return []string{"wait", spec}
	case "bg":
		// Every job already runs in the background, so this reports it.
		if len(args) == 1 {
			return []string{"jobs", "%+"}
		}
		return append([]string{"jobs"}, args[1:]...)
	case "logout":
		return append([]string{"exit"}, args[1:]...)
	case "compgen":
		var script strings.Builder
		script.WriteString(standInPrefix + `compgen ` + compgenAliasesFlag + ` "$(alias)"`)
		for _, arg := range args[1:] {
			quoted, err := syntax.Quote(arg, syntax.LangBash)
			if err != nil {
				return append([]string{standInPrefix + "compgen"}, args[1:]...)
			}
			script.WriteString(" " + quoted)
		}
		return []string{"eval", script.String()}
	case "history":
		return append([]string{standInPrefix + "history"}, args[1:]...)
	}
	return args
}

// runHistory lists or clears the line editor's history, which UseHistory
// handed to the shell.
func runHistory(_ context.Context, s *Shell, hc *interp.HandlerContext, args []string) uint8 {
	clearList := false
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && len(args[0]) > 1 {
		if args[0] == "--" {
			args = args[1:]
			break
		}
		if args[0] != "-c" {
			fprintf(hc.Stderr, "history: %s: invalid option\nhistory: usage: history [-c] [n]\n", args[0])
			return 2
		}
		clearList = true
		args = args[1:]
	}
	if s.historyList == nil {
		fprintf(hc.Stderr, "history: no history list is available in this shell\n")
		return 1
	}
	if clearList {
		s.historyClear()
		return 0
	}
	lines := s.historyList()
	all := len(lines)
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 0 {
			fprintf(hc.Stderr, "history: %s: numeric argument required\n", args[0])
			return 1
		}
		if n < len(lines) {
			lines = lines[len(lines)-n:]
		}
	}
	// bash numbers the whole list, so a trimmed listing keeps its numbers.
	first := all - len(lines) + 1
	for i, line := range lines {
		fprintf(hc.Stdout, "%5d  %s\n", first+i, line)
	}
	return 0
}

// runCompgen prints the completions the shell knows for a word, as bash's
// compgen does. Completion specifications (-o -C -F -G -X) are accepted and
// ignored, and users, groups, services and jobs yield nothing.
func runCompgen(_ context.Context, s *Shell, hc *interp.HandlerContext, args []string) uint8 {
	var actions []string
	var aliasOutput, wordlist, prefix, suffix string
	flagActions := map[rune]string{
		'a': "alias", 'b': "builtin", 'c': "command", 'd': "directory",
		'e': "export", 'f': "file", 'k': "keyword", 'v': "variable",
		'g': "group", 'j': "job", 's': "service", 'u': "user",
	}
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && len(args[0]) > 1 {
		flag := args[0]
		if flag == "--" {
			args = args[1:]
			break
		}
		switch flag {
		case compgenAliasesFlag, "-A", "-W", "-P", "-S", "-o", "-C", "-F", "-G", "-X":
			if len(args) < 2 {
				fprintf(hc.Stderr, "compgen: %s: option requires an argument\n", flag)
				return 2
			}
			switch flag {
			case compgenAliasesFlag:
				aliasOutput = args[1]
			case "-A":
				actions = append(actions, args[1])
			case "-W":
				wordlist = args[1]
			case "-P":
				prefix = args[1]
			case "-S":
				suffix = args[1]
			}
			args = args[2:]
			continue
		}
		for _, c := range flag[1:] {
			action, ok := flagActions[c]
			if !ok {
				fprintf(hc.Stderr, "compgen: -%c: invalid option\ncompgen: usage: compgen [-abcdefgjksuv] [-o option] [-A action] [-W wordlist] [-P prefix] [-S suffix] [word]\n", c)
				return 2
			}
			actions = append(actions, action)
		}
		args = args[1:]
	}
	word := ""
	if len(args) > 0 {
		word = args[0]
	}

	candidates := strings.Fields(wordlist)
	for _, action := range actions {
		candidates = append(candidates, s.compgenWords(hc, action, word, aliasOutput)...)
	}
	seen := map[string]bool{}
	matched := 0
	for _, c := range candidates {
		if !strings.HasPrefix(c, word) || seen[c] {
			continue
		}
		seen[c] = true
		matched++
		fprintf(hc.Stdout, "%s%s%s\n", prefix, c, suffix)
	}
	if matched == 0 {
		return 1
	}
	return 0
}

// compgenWords is the sorted candidate list of one compgen action.
func (s *Shell) compgenWords(hc *interp.HandlerContext, action, word, aliasOutput string) []string {
	var out []string
	switch action {
	case "alias":
		// Lines of the form alias name='value'.
		for _, line := range strings.Split(aliasOutput, "\n") {
			if rest, ok := strings.CutPrefix(line, "alias "); ok {
				if name, _, ok := strings.Cut(rest, "="); ok {
					out = append(out, name)
				}
			}
		}
	case "builtin":
		for _, name := range bashBuiltinNames {
			if interp.IsBuiltin(name) || slices.Contains(ownBuiltins, name) {
				out = append(out, name)
			}
		}
	case "keyword":
		out = append(out, bashKeywords...)
	case "function":
		for name := range s.Runner.Funcs {
			out = append(out, name)
		}
	case "variable", "export", "arrayvar":
		hc.Env.Each(func(name string, vr expand.Variable) bool {
			switch {
			case !vr.IsSet():
			case action == "export" && !vr.Exported:
			case action == "arrayvar" && vr.Kind != expand.Indexed && vr.Kind != expand.Associative:
			default:
				out = append(out, name)
			}
			return true
		})
	case "command":
		out = append(out, s.compgenWords(hc, "alias", word, aliasOutput)...)
		out = append(out, s.compgenWords(hc, "builtin", word, aliasOutput)...)
		out = append(out, s.compgenWords(hc, "function", word, aliasOutput)...)
		out = append(out, AppletNames()...)
		for _, dir := range filepath.SplitList(hc.Env.Get("PATH").String()) {
			entries, err := afero.ReadDir(s.FS, dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() {
					out = append(out, e.Name())
				}
			}
		}
	case "file", "directory":
		out = s.compgenPaths(hc, word, action == "directory")
	case "signal":
		for _, name := range signalNames {
			out = append(out, "SIG"+name)
		}
	}
	sort.Strings(out)
	return out
}

// compgenPaths lists the paths that start with word, as written, so a relative
// word gives relative paths. Dot files show only for a word naming them.
func (s *Shell) compgenPaths(hc *interp.HandlerContext, word string, directoriesOnly bool) []string {
	dir, base := slashpath.Split(word)
	search := dir
	if !slashpath.IsAbs(search) {
		search = slashpath.Join(hc.Dir, search)
	}
	entries, err := afero.ReadDir(s.FS, slashpath.Clean(search))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, base) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".")) {
			continue
		}
		if directoriesOnly && !e.IsDir() {
			continue
		}
		out = append(out, dir+name)
	}
	return out
}

// ownBuiltins are the builtins standInRename provides.
var ownBuiltins = []string{"compgen", "history", "fg", "bg", "logout", "help"}

// bashBuiltinNames is bash 5's builtin list. compgen -b offers those this
// shell runs.
var bashBuiltinNames = []string{
	".", ":", "[", "alias", "bg", "bind", "break", "builtin", "caller", "cd",
	"command", "compgen", "complete", "compopt", "continue", "declare", "dirs",
	"disown", "echo", "enable", "eval", "exec", "exit", "export", "false", "fc",
	"fg", "getopts", "hash", "help", "history", "jobs", "kill", "let", "local",
	"logout", "mapfile", "popd", "printf", "pushd", "pwd", "read", "readarray",
	"readonly", "return", "set", "shift", "shopt", "source", "suspend", "test",
	"times", "trap", "true", "type", "typeset", "ulimit", "umask", "unalias",
	"unset", "wait",
}

var bashKeywords = []string{
	"!", "[[", "]]", "case", "coproc", "do", "done", "elif", "else", "esac",
	"fi", "for", "function", "if", "in", "select", "then", "time", "until",
	"while", "{", "}",
}

var signalNames = []string{
	"HUP", "INT", "QUIT", "ILL", "TRAP", "ABRT", "BUS", "FPE", "KILL", "USR1",
	"SEGV", "USR2", "PIPE", "ALRM", "TERM", "CHLD", "CONT", "STOP", "TSTP",
	"TTIN", "TTOU", "URG", "XCPU", "XFSZ", "VTALRM", "PROF", "WINCH", "IO", "SYS",
}
