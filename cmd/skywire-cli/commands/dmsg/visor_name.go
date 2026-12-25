// Package clidmsg cmd/skywire-cli/commands/dmsg/visor_name.go c4-vis-cli
package clidmsg

import (
	"errors"
	"os"
	"regexp"
	"slices"

	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
)

// visorNamePathRe matches `name:path`. Two characters at least, so a Windows
// drive letter stays a local path.
var visorNamePathRe = regexp.MustCompile(`^([^/\\:]{2,}):(.*)$`)

// scpVisorNamed reads the visor name out of an scp argument. A local file of
// that exact name wins, as `./` in front of it would.
func scpVisorNamed(arg string) (name, path string, ok bool) {
	scheme, rest := internal.SplitTargetScheme(arg)
	m := visorNamePathRe.FindStringSubmatch(rest)
	if m == nil {
		return "", "", false
	}
	if _, err := os.Stat(rest); scheme == "" && err == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// scpArgsKeyed replaces the visor name in the sources or in dst with the
// visor's key. When one side holds a key already, the other is local.
func scpArgsKeyed(sources []string, dst string, visorKey func(name string) (cipher.PubKey, error)) ([]string, string, error) {
	argKeyed := func(arg string) bool {
		_, rest := internal.SplitTargetScheme(arg)
		_, _, ok := splitPKPath(rest)
		return ok
	}
	argNamed := func(arg string) bool {
		_, _, ok := scpVisorNamed(arg)
		return ok
	}
	argKey := func(arg string) (string, error) {
		name, path, ok := scpVisorNamed(arg)
		if !ok || argKeyed(arg) {
			return arg, nil
		}
		pk, err := visorKey(name)
		if err != nil {
			return "", err
		}
		if scheme, _ := internal.SplitTargetScheme(arg); scheme != "" {
			return scheme + "://" + pk.Hex() + ":" + path, nil
		}
		return pk.Hex() + ":" + path, nil
	}
	if argKeyed(dst) {
		return sources, dst, nil
	}
	if !slices.ContainsFunc(sources, argKeyed) {
		if argNamed(dst) && slices.ContainsFunc(sources, argNamed) {
			return nil, "", errors.New("scp: only one side may name a visor; write ./ before a local file name with a colon")
		}
		if argNamed(dst) {
			dst, err := argKey(dst)
			return sources, dst, err
		}
	}
	keyed := make([]string, len(sources))
	for i, src := range sources {
		var err error
		if keyed[i], err = argKey(src); err != nil {
			return nil, "", err
		}
	}
	return keyed, dst, nil
}

// catTargetKeyed replaces the name in <name>:<port> with the visor's key.
func catTargetKeyed(target string, visorKey func(name string) (cipher.PubKey, error)) (string, error) {
	m := visorNamePathRe.FindStringSubmatch(target)
	if m == nil {
		return target, nil
	}
	pk, err := visorKey(m[1])
	if err != nil {
		return "", err
	}
	return pk.Hex() + ":" + m[2], nil
}

func visorKeyLookup(cmdFlags *pflag.FlagSet) func(string) (cipher.PubKey, error) {
	return func(name string) (cipher.PubKey, error) { return clirpc.VisorKey(cmdFlags, name) }
}
