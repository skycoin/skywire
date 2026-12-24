// Package clirpc cmd/skywire-cli/commands/rpc/visor_name.go c4-vis-cli
package clirpc

import (
	"fmt"
	"strings"

	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// VisorKey returns the public key that s is, or the key of the visor that s
// names. A name is a contact or the hostname of a visor attached to the
// hypervisor of the local visor. A key always wins over a name.
func VisorKey(cmdFlags *pflag.FlagSet, s string) (cipher.PubKey, error) {
	s = strings.TrimSpace(s)
	var pk cipher.PubKey
	keyErr := pk.Set(s)
	if keyErr == nil {
		return pk, nil
	}
	if s == "" {
		return cipher.PubKey{}, fmt.Errorf("no public key or name given: %w", keyErr)
	}
	rc, err := ClientQuiet(cmdFlags)
	if err != nil {
		return cipher.PubKey{}, fmt.Errorf("%q is not a public key, and looking it up as a name needs the local visor: %w", s, err)
	}
	book, bookErr := rc.ContactsList()
	hosts, hostsErr := visorHostnames(rc)
	pk, err = visorNamed(s, book, hosts)
	if err != nil && bookErr != nil {
		return cipher.PubKey{}, fmt.Errorf("%w (contacts: %w)", err, bookErr)
	}
	if err != nil && hostsErr != nil {
		return cipher.PubKey{}, fmt.Errorf("%w (attached visors: %w)", err, hostsErr)
	}
	return pk, err
}

// VisorTargetKeyed replaces the name in a [scheme://]<name>[@host:port] target
// with the visor's key. A target that holds a key comes back unchanged.
func VisorTargetKeyed(cmdFlags *pflag.FlagSet, target string) (string, error) {
	scheme, rest := internal.SplitTargetScheme(target)
	name, address, direct := strings.Cut(rest, "@")
	var pk cipher.PubKey
	if pk.Set(name) == nil {
		return target, nil
	}
	pk, err := VisorKey(cmdFlags, name)
	if err != nil {
		return "", err
	}
	keyed := pk.Hex()
	if direct {
		keyed += "@" + address
	}
	if scheme != "" {
		keyed = scheme + "://" + keyed
	}
	return keyed, nil
}

// visorHostnames falls back to the slower full list on a visor that predates
// HVVisorHostnames.
func visorHostnames(rc visorapi.API) ([]visorapi.VisorHostname, error) {
	hosts, err := rc.HVVisorHostnames()
	if err == nil {
		return hosts, nil
	}
	visors, err := rc.HVListVisors()
	if err != nil {
		return nil, err
	}
	for _, v := range visors {
		if !v.Local {
			hosts = append(hosts, visorapi.VisorHostname{PK: v.PK, Hostname: v.Hostname})
		}
	}
	return hosts, nil
}

// visorNamed finds the one visor called name. Several visors with that name
// are an error that lists their keys, since a command must not go to a guess.
func visorNamed(name string, book []contacts.Contact, hosts []visorapi.VisorHostname) (cipher.PubKey, error) {
	var keys []cipher.PubKey
	sources := make(map[cipher.PubKey]string)
	found := func(pk cipher.PubKey, source string) {
		if _, ok := sources[pk]; !ok {
			keys = append(keys, pk)
			sources[pk] = source
		}
	}
	for _, c := range book {
		if strings.EqualFold(c.Name, name) || contacts.Label(c.Name) == strings.ToLower(name) {
			for _, pk := range c.Keys {
				found(pk, fmt.Sprintf("contact %q", c.Name))
			}
		}
	}
	if strings.EqualFold(name, "localhost") {
		if len(keys) == 0 {
			return cipher.PubKey{}, fmt.Errorf("many machines call themselves %q, give the key or a contact name", name)
		}
		hosts = nil
	}
	for _, h := range hosts {
		if strings.EqualFold(h.Hostname, name) {
			found(h.PK, "attached visor")
		}
	}
	switch len(keys) {
	case 0:
		return cipher.PubKey{}, fmt.Errorf("%q is not a public key, a contact with a key or the hostname of an attached visor", name)
	case 1:
		return keys[0], nil
	}
	var list strings.Builder
	for _, pk := range keys {
		fmt.Fprintf(&list, "\n  %s  %s", pk, sources[pk])
	}
	return cipher.PubKey{}, fmt.Errorf("%d visors are called %q, give the key of one or a contact name of its own:%s", len(keys), name, list.String())
}
