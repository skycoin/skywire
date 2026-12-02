package shell

// tee and sh, added for cxshell in skycoin-cx, which runs websh as the
// shell of its executor.

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/0magnet/afero"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// runTee copies stdin to stdout and to each file, appending with -a.
func runTee(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	flags, rest := parseFlags(args)
	content, err := io.ReadAll(hc.Stdin)
	if err != nil {
		return fail(hc, "tee", err)
	}
	code := 0
	for _, arg := range rest {
		flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if flags['a'] {
			flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		file, err := s.FS.OpenFile(resolveArg(hc, arg), flag, 0o644)
		if err == nil {
			_, err = file.Write(content)
			if closeError := file.Close(); err == nil {
				err = closeError
			}
		}
		if err != nil {
			code = fail(hc, "tee", err)
		}
	}
	if _, err := hc.Stdout.Write(content); err != nil {
		return fail(hc, "tee", err)
	}
	return code
}

// runSh runs a script in a subshell of this shell: sh -c SCRIPT [NAME
// [ARGS]], sh FILE [ARGS], or the script on stdin. bash is the same applet.
func runSh(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	var script, name string
	switch {
	case len(args) >= 2 && args[0] == "-c":
		script, args = args[1], args[2:]
		name = "sh"
		if len(args) > 0 {
			name, args = args[0], args[1:]
		}
	case len(args) >= 1 && !strings.HasPrefix(args[0], "-"):
		content, err := afero.ReadFile(s.FS, resolveArg(hc, args[0]))
		if err != nil {
			return fail(hc, "sh", err)
		}
		script, name, args = string(content), args[0], args[1:]
	default:
		content, err := io.ReadAll(hc.Stdin)
		if err != nil {
			return fail(hc, "sh", err)
		}
		script, name = string(content), "sh"
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(script), name)
	if err != nil {
		return fail(hc, "sh", err)
	}
	subshell := s.Runner.Subshell()
	subshell.Dir = hc.Dir
	for _, option := range []interp.RunnerOption{interp.StdIO(hc.Stdin, hc.Stdout, hc.Stderr), interp.Params(append([]string{"--"}, args...)...)} {
		if err := option(subshell); err != nil {
			return fail(hc, "sh", err)
		}
	}
	err = subshell.Run(ctx, file)
	var status interp.ExitStatus
	switch {
	case err == nil:
		return 0
	case errors.As(err, &status):
		return int(status)
	}
	return fail(hc, "sh", err)
}
