// Package cliconfig cmd/skywire-cli/commands/config/skyenvdefaults.go c4-vis-cli
package cliconfig

import (
	"strconv"

	"github.com/spf13/pflag"
)

// js autoconfig re-enters config gen in process after flag defaults were read from SKYENV.
// So record each expression and evaluate it again at run time for flags not set.

// skyenvFlagDefault is a flag defaulted from SKYENV, with its name, expression, value at
// registration and re-evaluation as a string.
type skyenvFlagDefault struct {
	name    string
	expr    string
	initVal string
	eval    func() string
}

// skyenvFlagDefaults is keyed by flag set so that a command (or a test)
// only ever refreshes its own flags.
var skyenvFlagDefaults = map[*pflag.FlagSet][]skyenvFlagDefault{}

func recordSkyenvDefault(fs *pflag.FlagSet, name, expr string, eval func() string) {
	skyenvFlagDefaults[fs] = append(skyenvFlagDefaults[fs], skyenvFlagDefault{
		name:    name,
		expr:    expr,
		initVal: eval(),
		eval:    eval,
	})
}

// refreshSkyenvDefaults applies the env file's current values to flags not set on the
// command line. It leaves Changed alone, since callers use it to tell defaults apart.
func refreshSkyenvDefaults(fs *pflag.FlagSet) {
	for _, d := range skyenvFlagDefaults[fs] {
		f := fs.Lookup(d.name)
		if f == nil || f.Changed {
			continue
		}
		v := d.eval()
		if v == f.Value.String() {
			continue
		}
		if err := f.Value.Set(v); err != nil {
			continue
		}
		f.DefValue = v
	}
}

// The registration helpers below mirror the pflag methods they wrap,
// taking the SKYENV expression where pflag takes a literal default.

func skyenvStringVar(fs *pflag.FlagSet, p *string, name, expr, usage string) {
	fs.StringVar(p, name, scriptExecString(expr), usage)
	recordSkyenvDefault(fs, name, expr, func() string { return scriptExecString(expr) })
}

func skyenvStringVarP(fs *pflag.FlagSet, p *string, name, shorthand, expr, usage string) {
	fs.StringVarP(p, name, shorthand, scriptExecString(expr), usage)
	recordSkyenvDefault(fs, name, expr, func() string { return scriptExecString(expr) })
}

func skyenvArrayVar(fs *pflag.FlagSet, p *string, name, expr, usage string) {
	fs.StringVar(p, name, scriptExecArray(expr), usage)
	recordSkyenvDefault(fs, name, expr, func() string { return scriptExecArray(expr) })
}

func skyenvArrayVarP(fs *pflag.FlagSet, p *string, name, shorthand, expr, usage string) {
	fs.StringVarP(p, name, shorthand, scriptExecArray(expr), usage)
	recordSkyenvDefault(fs, name, expr, func() string { return scriptExecArray(expr) })
}

func skyenvBoolVar(fs *pflag.FlagSet, p *bool, name, expr, usage string) {
	fs.BoolVar(p, name, scriptExecBool(expr), usage)
	recordSkyenvDefault(fs, name, expr, func() string { return strconv.FormatBool(scriptExecBool(expr)) })
}

func skyenvBoolVarP(fs *pflag.FlagSet, p *bool, name, shorthand, expr, usage string) {
	fs.BoolVarP(p, name, shorthand, scriptExecBool(expr), usage)
	recordSkyenvDefault(fs, name, expr, func() string { return strconv.FormatBool(scriptExecBool(expr)) })
}

func skyenvIntVar(fs *pflag.FlagSet, p *int, name, expr, usage string) {
	fs.IntVar(p, name, scriptExecInt(expr), usage)
	recordSkyenvDefault(fs, name, expr, func() string { return strconv.Itoa(scriptExecInt(expr)) })
}
