// Package clirpc cmd/skywire-cli/commands/rpc/visor_name_test.go c4-vis-cli
package clirpc

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestVisorNamed(t *testing.T) {
	var pks []cipher.PubKey
	for range 6 {
		pk, _ := cipher.GenerateKeyPair()
		pks = append(pks, pk)
	}
	book := []contacts.Contact{
		{Name: "My Server", Keys: pks[:1]},
		{Name: "prod02", Keys: pks[1:2]},
		{Name: "two keys", Keys: pks[2:4]},
		{Name: "mail only"},
	}
	hosts := []visorapi.VisorHostname{
		{PK: pks[1], Hostname: "prod02"},
		{PK: pks[2], Hostname: "mainframe"},
		{PK: pks[3], Hostname: "orangepi"},
		{PK: pks[4], Hostname: "orangepi"},
		{PK: pks[5], Hostname: "localhost"},
	}
	for name, want := range map[string]cipher.PubKey{
		"my server": pks[0],
		"my-server": pks[0],
		"prod02":    pks[1], // the contact and the hostname are one visor
		"MainFrame": pks[2],
	} {
		got, err := visorNamed(name, book, hosts)
		require.NoError(t, err, name)
		require.Equal(t, want, got, name)
	}
	for _, name := range []string{"nobody", "mail only", "localhost"} {
		_, err := visorNamed(name, book, hosts)
		require.Error(t, err, name)
	}
	for _, name := range []string{"orangepi", "two keys"} {
		_, err := visorNamed(name, book, hosts)
		require.ErrorContains(t, err, pks[3].Hex(), name)
	}

	// A contact may be called localhost, the hostname says nothing.
	got, err := visorNamed("localhost", []contacts.Contact{{Name: "localhost", Keys: pks[:1]}}, hosts)
	require.NoError(t, err)
	require.Equal(t, pks[0], got)

	// A contact and another visor's hostname with the same name.
	_, err = visorNamed("mainframe", []contacts.Contact{{Name: "mainframe", Keys: pks[:1]}}, hosts)
	require.ErrorContains(t, err, pks[0].Hex())
	require.ErrorContains(t, err, pks[2].Hex())
}

// A key is taken as it is, with no visor needed.
func TestVisorTargetKeyed_KeyUnchanged(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	for _, target := range []string{pk.Hex(), "dmsg://" + pk.Hex(), "tcp://" + pk.Hex() + "@192.0.2.1:2022"} {
		got, err := VisorTargetKeyed(pflag.NewFlagSet("t", pflag.ContinueOnError), target)
		require.NoError(t, err)
		require.Equal(t, target, got)
	}
}
