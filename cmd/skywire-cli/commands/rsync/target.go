//go:build !(js && wasm)

// Package clirsync cmd/skywire-cli/commands/rsync/target.go c4-vis-cli
package clirsync

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/pty"
)

// remotePathRe matches [user@]host:path. A host has two characters at least,
// so a Windows drive letter stays local. host::module is an rsync server.
var remotePathRe = regexp.MustCompile(`^(?:([^@:/\\]+)@)?([^@:/\\]{2,}):([^:].*|)$`)

// visorJob is a copy with a visor on one side.
type visorJob struct {
	upload      bool
	pk          cipher.PubKey
	user        string
	scheme      string
	remotePaths []string
}

// visorPath is one argument that names a visor.
type visorPath struct {
	pk     cipher.PubKey
	user   string
	scheme string
	path   string
}

func visorKeyLookup(cmdFlags *pflag.FlagSet) func(string) (cipher.PubKey, error) {
	return func(name string) (cipher.PubKey, error) { return clirpc.VisorKey(cmdFlags, name) }
}

// visorJobOf returns what paths ask of a visor, or nil when they name none.
// ssh is set when -e names a remote shell.
func visorJobOf(paths []string, ssh bool, visorKey func(string) (cipher.PubKey, error)) (*visorJob, error) {
	found := make([]*visorPath, len(paths))
	count := 0
	for i, path := range paths {
		var err error
		if found[i], err = visorPathOf(path, ssh, visorKey); err != nil {
			return nil, err
		}
		if found[i] != nil {
			count++
		}
	}
	if count == 0 {
		return nil, nil
	}
	last := len(paths) - 1
	if found[last] != nil && last > 0 {
		if count > 1 {
			return nil, errors.New("rsync: only one side may be a visor")
		}
		target := found[last]
		return &visorJob{upload: true, pk: target.pk, user: target.user, scheme: target.scheme, remotePaths: []string{target.path}}, nil
	}
	sources := found[:max(last, 1)]
	job := &visorJob{pk: sources[0].pkOrNull(), remotePaths: make([]string, 0, len(sources))}
	for i, source := range sources {
		if source == nil || source.pk != job.pk || source.user != sources[0].user || source.scheme != sources[0].scheme {
			return nil, fmt.Errorf("rsync: all sources must be on the same visor, and %s is not", paths[i])
		}
		job.remotePaths = append(job.remotePaths, source.path)
	}
	job.user, job.scheme = sources[0].user, sources[0].scheme
	return job, nil
}

func (p *visorPath) pkOrNull() cipher.PubKey {
	if p == nil {
		return cipher.PubKey{}
	}
	return p.pk
}

// visorPathOf returns the visor that arg names, or nil when arg is local or
// for ssh. A name is a visor only when the local visor knows it.
func visorPathOf(arg string, ssh bool, visorKey func(string) (cipher.PubKey, error)) (*visorPath, error) {
	scheme, rest := internal.SplitTargetScheme(arg)
	if scheme == internal.TransportTCP {
		return nil, errors.New("rsync: tcp:// is not supported; use skynet:// or dmsg://")
	}
	m := remotePathRe.FindStringSubmatch(rest)
	if m == nil {
		if scheme != "" {
			return nil, fmt.Errorf("rsync: %s has no visor and path, as in %s://<pk>:path", arg, scheme)
		}
		return nil, nil
	}
	found := &visorPath{user: m[1], scheme: scheme, path: m[3]}
	if found.user != "" && !pty.RemoteUserNameValid(found.user) {
		if scheme != "" {
			return nil, fmt.Errorf("rsync: %q is not a valid user name", found.user)
		}
		return nil, nil
	}
	host := m[2]
	switch {
	case found.pk.Set(host) == nil:
		if ssh {
			return nil, fmt.Errorf("rsync: %s is a visor, which -e cannot reach", host)
		}
		return found, nil
	case scheme != "":
		pk, err := visorKey(host)
		if err != nil {
			return nil, fmt.Errorf("rsync: %w", err)
		}
		found.pk = pk
		return found, nil
	case ssh || found.user != "" || strings.HasPrefix(rest, "["):
		return nil, nil
	}
	pk, err := visorKey(host)
	if err != nil {
		return nil, nil //nolint:nilerr // an ssh host
	}
	cmdutil.Eprintf("%s is the visor %s (use -e ssh for an ssh host of this name)\n", host, pk) //nolint:errcheck
	found.pk = pk
	return found, nil
}
