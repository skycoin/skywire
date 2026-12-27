// Package commands cmd/apps/skynet/commands/skynet_test.go c4-app-skynet
//
// Covers createRPCClient only, since RunSkynet goes through app.NewClient, which Fatals
// without the visor's environment.
package commands

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCreateRPCClientDialError verifies a malformed/unreachable address is
// surfaced as an error rather than a client.
func TestCreateRPCClientDialError(t *testing.T) {
	// A missing-port address fails net.DialTimeout immediately (no waiting on
	// the 5s timeout).
	client, _, err := createRPCClient("missing-port")
	assert.Error(t, err)
	assert.Nil(t, client)
}

// TestCreateRPCClientSuccess checks that a reachable TCP endpoint gives a non-nil client.
// The listener need not speak RPC.
func TestCreateRPCClientSuccess(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close() //nolint:errcheck

	client, _, err := createRPCClient(ln.Addr().String())
	require.NoError(t, err)
	assert.NotNil(t, client)
}

func TestParseWhitelist(t *testing.T) {
	a := "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c"
	b := "027087fe40d97f7f0be4a0dc768462ddbb371d4b9e7679d4f11f117d757b9856ed"
	keys, err := parseWhitelist(" " + a + ", ," + b)
	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.Equal(t, a, keys[0].Hex())

	keys, err = parseWhitelist("")
	require.NoError(t, err)
	assert.Empty(t, keys)

	_, err = parseWhitelist("notakey")
	require.Error(t, err)
}

func TestParsePorts(t *testing.T) {
	ports, err := parsePorts(" 8080, ,9000")
	require.NoError(t, err)
	assert.Equal(t, []int{8080, 9000}, ports)
	for _, bad := range []string{"8080abc", "0", "65536", "x"} {
		_, err := parsePorts(bad)
		assert.Error(t, err, bad)
	}
}
