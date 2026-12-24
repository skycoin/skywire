// Package clidmsg cmd/skywire-cli/commands/dmsg/visor_name.go c4-vis-cli
package clidmsg

import (
	"errors"
	"os"
	"regexp"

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

// scpArgsKeyed replaces a visor name in src or dst with the visor's key. When
// one of them holds a key already, the other is a local path.
func scpArgsKeyed(src, dst string, visorKey func(name string) (cipher.PubKey, error)) (string, string, error) {
	for _, arg := range []string{src, dst} {
		_, rest := internal.SplitTargetScheme(arg)
		if _, _, keyed := splitPKPath(rest); keyed {
			return src, dst, nil
		}
	}
	srcName, srcPath, srcNamed := scpVisorNamed(src)
	dstName, dstPath, dstNamed := scpVisorNamed(dst)
	keyed := func(arg, name, path string) (string, error) {
		pk, err := visorKey(name)
		if err != nil {
			return "", err
		}
		if scheme, _ := internal.SplitTargetScheme(arg); scheme != "" {
			return scheme + "://" + pk.Hex() + ":" + path, nil
		}
		return pk.Hex() + ":" + path, nil
	}
	var err error
	switch {
	case srcNamed && dstNamed:
		return "", "", errors.New("scp: only one of <src>/<dst> may name a visor; write ./ before a local file name with a colon")
	case srcNamed:
		src, err = keyed(src, srcName, srcPath)
	case dstNamed:
		dst, err = keyed(dst, dstName, dstPath)
	}
	return src, dst, err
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
