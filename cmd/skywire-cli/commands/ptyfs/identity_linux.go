//go:build linux && !android

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/identity_linux.go c4-vis-cli
//
// destination parsing and identity loading for the Linux mount path. Linux only, or they
// would be flagged as unused on other platforms.
package cliptyfs

import (
	"fmt"
	"regexp"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// ptyfsDestRE matches `[tcp://]<pk>@<host>:<port>`, kept as a copy so ptyfs stays
// standalone.
var ptyfsDestRE = regexp.MustCompile(`^(?:tcp://)?([a-f0-9]{66}|[a-z2-7]{53})@(.+:[^:]+)$`)

// parsePTYFSDestination splits `<pk>@<host>:<port>` (with optional
// `tcp://` prefix) into the remote PK and the dial-target address.
func parsePTYFSDestination(dest string) (cipher.PubKey, string, error) {
	m := ptyfsDestRE.FindStringSubmatch(dest)
	if m == nil {
		return cipher.PubKey{}, "", fmt.Errorf("ptyfs: destination %q must be <pk>@<host:port> (optionally prefixed tcp://)", dest)
	}
	var pk cipher.PubKey
	if err := pk.Set(m[1]); err != nil {
		return cipher.PubKey{}, "", fmt.Errorf("ptyfs: destination PK invalid: %w", err)
	}
	return pk, m[2], nil
}

// injectDefaultPort adds a port to `<pk>@<host>`. IPv6 literals must carry their own.
func injectDefaultPort(dest, defPort string) string {
	at := -1
	for i := 0; i < len(dest); i++ {
		if dest[i] == '@' {
			at = i
			break
		}
	}
	if at < 0 || at == len(dest)-1 {
		return dest
	}
	host := dest[at+1:]
	for i := 0; i < len(host); i++ {
		if host[i] == ':' {
			return dest
		}
	}
	return dest + ":" + defPort
}

// resolvePTYFSIdentity picks --sk, else DMSGPTY_SK, else the visor SK if useVisorKey, else a
// random key.
func resolvePTYFSIdentity(skFlag cipher.SecKey, useVisorKey bool) (cipher.PubKey, cipher.SecKey) {
	var zero cipher.SecKey
	sk := skFlag
	if sk == zero {
		if env := cmdutil.Getenv("DMSGPTY_SK"); env != "" {
			_ = sk.Set(env) //nolint:errcheck,gosec
		}
	}
	if sk == zero && useVisorKey {
		confPath := visorconfig.SkywireConfig()
		conf, err := visorconfig.ReadFile(confPath)
		if err != nil {
			cmdutil.Eprintf("ptyfs: --visor-key read %s: %v\n", confPath, err) //nolint:errcheck
			cmdutil.Exit(1)
		}
		if conf.SK == zero {
			cmdutil.Eprintf("ptyfs: --visor-key: visor config %s has empty SK\n", confPath) //nolint:errcheck
			cmdutil.Exit(1)
		}
		sk = conf.SK
	}
	if sk == zero {
		pk, fresh := cipher.GenerateKeyPair()
		return pk, fresh
	}
	pk, err := sk.PubKey()
	if err != nil {
		cmdutil.Eprintf("ptyfs: failed to derive PK from --sk: %v\n", err) //nolint:errcheck
		cmdutil.Exit(1)
	}
	return pk, sk
}
