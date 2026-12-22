// Package cmdutil pkg/cmdutil/env.go c1-com-util
package cmdutil

import (
	"os"
	"strings"
)

// LookupEnv is os.LookupEnv for the calling command: the environment its
// in-process run (RunEnv) was given, or the process's own.
func LookupEnv(key string) (string, bool) {
	if r := current(); r != nil && r.env != nil {
		v, ok := r.env[key]
		return v, ok
	}
	return os.LookupEnv(key)
}

// Getenv is os.Getenv for the calling command, as LookupEnv.
func Getenv(key string) string {
	v, _ := LookupEnv(key)
	return v
}

// Environ is os.Environ for the calling command, as LookupEnv. A command gives
// it to the programs it starts.
func Environ() []string {
	r := current()
	if r == nil || r.env == nil {
		return os.Environ()
	}
	list := make([]string, 0, len(r.env))
	for k, v := range r.env {
		list = append(list, k+"="+v)
	}
	return list
}

// envMap parses KEY=value entries, the last of a repeated key winning.
func envMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// envInherited is the environment of the run the caller belongs to, which a
// run it starts gets too, or nil for the process's own.
func envInherited() map[string]string {
	if r := current(); r != nil {
		return r.env
	}
	return nil
}

// FlagGiven reports whether the in-process run the caller belongs to was given
// --name. Flags are shared between runs, so their Changed cannot tell.
func FlagGiven(name string) bool {
	r := current()
	if r == nil {
		return false
	}
	for _, a := range r.args {
		if a == "--" {
			return false
		}
		if a == "--"+name || strings.HasPrefix(a, "--"+name+"=") {
			return true
		}
	}
	return false
}
