package pty

import (
	"context"
	"net"
	"net/url"
	"os/user"
	"testing"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestSubsystemURIForUser(t *testing.T) {
	require.Equal(t, SftpURI, SubsystemURIForUser(SftpURI, ""))
	require.Equal(t, "dmsgpty/sftp-as/alice", SubsystemURIForUser(SftpURI, "alice"))
	uri, err := url.Parse(SubsystemURIForUser(ExecStreamURI, "bob"))
	require.NoError(t, err)
	require.Equal(t, "bob", subsystemURIUser(uri))
	plain, err := url.Parse(PtyURI)
	require.NoError(t, err)
	require.Equal(t, "", subsystemURIUser(plain))
	require.Equal(t, "", subsystemURIUser(nil))
}

func TestRemoteUserNameValid(t *testing.T) {
	for _, name := range []string{"alice", "a.b_c-d", "Z9"} {
		require.True(t, RemoteUserNameValid(name), name)
	}
	for _, name := range []string{"", "-x", "a/b", "a b", "../x", "abcdefghijabcdefghijabcdefghijabc"} {
		require.False(t, RemoteUserNameValid(name), name)
	}
}

func TestKeyAccessUserAllowed(t *testing.T) {
	current, err := user.Current()
	require.NoError(t, err)
	own := current.Username
	listed := KeyAccess{User: "alice", Users: []string{"bob"}}
	require.True(t, keyAccessUserAllowed(listed, true, "alice"))
	require.True(t, keyAccessUserAllowed(listed, true, "bob"))
	require.False(t, keyAccessUserAllowed(listed, true, "carol"))
	// A key limited to alice may not ask for the visor's own user.
	require.Equal(t, own == "alice", keyAccessUserAllowed(listed, true, own))
	// A key with no user limit may ask only for the visor's own user.
	require.True(t, keyAccessUserAllowed(KeyAccess{}, false, own))
	require.True(t, keyAccessUserAllowed(KeyAccess{Root: "/x"}, true, own))
	if own != "root" {
		require.False(t, keyAccessUserAllowed(KeyAccess{}, false, "root"))
	}
}

// sftpOverMux serves mux for pk on one end of a pipe and returns the other.
func sftpOverMux(t *testing.T, mux hostMux, pk cipher.PubKey) net.Conn {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	ctx, cancel := context.WithCancel(withRemotePK(context.Background(), pk))
	done := make(chan struct{})
	go func() {
		_ = mux.ServeConn(ctx, serverConn) //nolint:errcheck
		close(done)
	}()
	t.Cleanup(func() {
		_ = clientConn.Close() //nolint:errcheck
		cancel()
		<-done
	})
	return clientConn
}

func TestRemoteUserOverMux(t *testing.T) {
	current, err := user.Current()
	require.NoError(t, err)
	pk, _ := cipher.GenerateKeyPair()
	h := NewHost(nil, nil)

	// The visor's own user is served to a key without limits. A Windows
	// name such as DOMAIN\user is not a valid remote user name.
	if RemoteUserNameValid(current.Username) {
		client, err := sftp.NewClientPipe(mustOpenSftp(t, sftpOverMux(t, dmsgEndpoints(h), pk), current.Username))
		require.NoError(t, err)
		_, err = client.Getwd()
		require.NoError(t, err)
		require.NoError(t, client.Close())
	}

	// Another user is refused before the host accepts, with the reason.
	if current.Username != "root" {
		_, err = OpenSftpConnAs(sftpOverMux(t, dmsgEndpoints(h), pk), "root")
		require.ErrorContains(t, err, `refused to serve this key as user "root"`)
	}

	// A host that predates remote users refuses instead of serving.
	var oldMux hostMux
	require.NoError(t, oldMux.HandleConn(SftpURI, handleSftp(h)))
	_, err = OpenSftpConnAs(sftpOverMux(t, oldMux, pk), current.Username)
	require.Error(t, err)
}

func mustOpenSftp(t *testing.T, conn net.Conn, user string) (net.Conn, net.Conn) {
	t.Helper()
	rwc, err := OpenSftpConnAs(conn, user)
	require.NoError(t, err)
	return rwc.(net.Conn), rwc.(net.Conn)
}
