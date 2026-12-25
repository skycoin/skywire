//go:build !(js && wasm)

// Package clirsync cmd/skywire-cli/commands/rsync/rsync_test.go c4-vis-cli
package clirsync

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/0magnet/rsync/rsyncclient"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pty"
)

// copyWithServer runs a copy between this process as the client and serve,
// limited to root when that is set.
func copyWithServer(t *testing.T, root string, upload bool, local, remote []string, options ...string) error {
	t.Helper()
	clientOptions := []rsyncclient.Option{
		rsyncclient.DontRestrict(),
		rsyncclient.WithStdout(writerNopCloser{io.Discard}),
		rsyncclient.WithStderr(writerNopCloser{io.Discard}),
	}
	if upload {
		clientOptions = append(clientOptions, rsyncclient.WithSender())
	}
	client, err := rsyncclient.New(options, clientOptions...)
	require.NoError(t, err)
	command := client.ServerCommandOptions("")
	request := pty.RsyncRequest{Options: command[:len(command)-2], Paths: remote}

	serverConn, clientConn := net.Pipe()
	go func() {
		// The handshake of the pty host comes before the stream.
		var length [1]byte
		_, _ = io.ReadFull(serverConn, length[:])                 //nolint:errcheck
		_, _ = io.CopyN(io.Discard, serverConn, int64(length[0])) //nolint:errcheck
		_, _ = serverConn.Write([]byte{0})                        //nolint:errcheck
		_ = serve(context.Background(), serverConn, root)         //nolint:errcheck
	}()
	var messages bytes.Buffer
	stream, err := pty.OpenRsyncConn(clientConn, "", request, &messages)
	require.NoError(t, err)
	_, err = client.Run(context.Background(), stream, local)
	return errors.Join(err, stream.Finish(err))
}

func fileWrite(t *testing.T, content string, name ...string) {
	t.Helper()
	path := filepath.Join(name...)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func fileRequire(t *testing.T, content string, name ...string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(name...)) //nolint:gosec // a test file
	require.NoError(t, err)
	require.Equal(t, content, string(got))
}

func TestUploadAndDownload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	here := t.TempDir()
	big := string(bytes.Repeat([]byte("0123456789abcdef"), 40_000))
	fileWrite(t, "a", here, "src", "a.txt")
	fileWrite(t, big, here, "src", "sub", "big")
	fileWrite(t, "log", here, "src", "sub", "x.log")
	fileWrite(t, "old", home, "photos", "old")
	fileWrite(t, "kept", home, "photos", "kept.log")

	require.NoError(t, copyWithServer(t, "", true, []string{here + "/src/"}, []string{"photos/"}, "-a", "--delete", "--exclude=*.log"))
	fileRequire(t, "a", home, "photos", "a.txt")
	fileRequire(t, big, home, "photos", "sub", "big")
	fileRequire(t, "kept", home, "photos", "kept.log")
	require.NoFileExists(t, filepath.Join(home, "photos", "old"))
	require.NoFileExists(t, filepath.Join(home, "photos", "sub", "x.log"))

	// A changed file comes back, by a wildcard.
	fileWrite(t, big+"!", home, "photos", "sub", "big")
	require.NoError(t, copyWithServer(t, "", false, []string{here + "/back/"}, []string{"~/photos/s*"}, "-a"))
	fileRequire(t, big+"!", here, "back", "sub", "big")

	require.Error(t, copyWithServer(t, "", false, []string{here + "/back/"}, []string{"missing"}, "-a"))
}

func TestServerRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	outside := t.TempDir()
	root := filepath.Join(outside, "root")
	here := t.TempDir()
	fileWrite(t, "secret", outside, "secret")
	fileWrite(t, "in", root, "in")
	fileWrite(t, "up", here, "up")
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "out")))

	for _, path := range []string{"../secret", "/../secret", "out/secret", "out/", "out/*", outside + "/secret"} {
		_ = copyWithServer(t, root, false, []string{here + "/got/"}, []string{path}, "-a") //nolint:errcheck
		require.NoFileExists(t, filepath.Join(here, "got", "secret"), path)
	}
	require.NoError(t, copyWithServer(t, root, false, []string{here + "/got/"}, []string{"/i*"}, "-a"))
	fileRequire(t, "in", here, "got", "in")

	for _, path := range []string{"out/", "out/new/", "/../../out/"} {
		_ = copyWithServer(t, root, true, []string{here + "/up"}, []string{path}, "-a", "--delete") //nolint:errcheck
		require.NoFileExists(t, filepath.Join(outside, "up"), path)
		require.NoFileExists(t, filepath.Join(outside, "new", "up"), path)
	}
	require.NoError(t, copyWithServer(t, root, true, []string{here + "/up"}, []string{"../../new/"}, "-a"))
	fileRequire(t, "up", root, "new", "up")
	fileRequire(t, "secret", outside, "secret")
}

func TestServerOptionsCheck(t *testing.T) {
	require.NoError(t, serverOptionsCheck([]string{"--server", "--sender", "-vnlogDtpr", "--delete"}))
	for _, options := range [][]string{
		nil, {"--sender"}, {"--server", "--daemon"}, {"--server", "--gokr.config=/etc/shadow"},
		{"--server", "--exclude-from=/etc/shadow"}, {"--server", "-e", "sh"}, {"--server", "/etc"},
	} {
		require.Error(t, serverOptionsCheck(options), options)
	}
}

func TestVisorJobOf(t *testing.T) {
	const keyHex = "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c"
	var pk cipher.PubKey
	require.NoError(t, pk.Set(keyHex))
	visorKey := func(name string) (cipher.PubKey, error) {
		if name == "prod02" {
			return pk, nil
		}
		return cipher.PubKey{}, errors.New("no such visor")
	}
	job := func(upload bool, user, scheme string, remote ...string) *visorJob {
		return &visorJob{upload: upload, pk: pk, user: user, scheme: scheme, remotePaths: remote}
	}
	for _, c := range []struct {
		paths []string
		ssh   bool
		want  *visorJob
		fails bool
	}{
		{paths: []string{"a/", "b/"}},
		{paths: []string{"a", keyHex + ":b"}, want: job(true, "", "", "b")},
		{paths: []string{keyHex + ":b/", "."}, want: job(false, "", "", "b/")},
		{paths: []string{keyHex + ":"}, want: job(false, "", "", "")},
		{paths: []string{"prod02:a", "prod02:b", "."}, want: job(false, "", "", "a", "b")},
		{paths: []string{"a", "alice@" + keyHex + ":b"}, want: job(true, "alice", "", "b")},
		{paths: []string{"a", "dmsg://alice@prod02:b"}, want: job(true, "alice", "dmsg", "b")},
		{paths: []string{"a", "prod02:b"}, ssh: true},
		{paths: []string{"a", "root@prod02:b"}},
		{paths: []string{"a", "example.com:b"}},
		{paths: []string{"a", "prod02::module/b"}},
		{paths: []string{"rsync://prod02/module", "b"}},
		{paths: []string{`C:\a`, "b"}},
		{paths: []string{"./prod02:a", "b"}},
		{paths: []string{"a", "skynet://unknown:b"}, fails: true},
		{paths: []string{"prod02:a", "prod02:b", "prod02:c"}, fails: true},
		{paths: []string{"prod02:a", "b", "c"}, fails: true},
		{paths: []string{"a", "tcp://" + keyHex + ":b"}, fails: true},
	} {
		got, err := visorJobOf(c.paths, c.ssh, visorKey)
		require.Equal(t, c.fails, err != nil, "%v: %v", c.paths, err)
		require.Equal(t, c.want, got, "%v", c.paths)
	}
}

func TestOwnFlagsCut(t *testing.T) {
	own, rest, err := ownFlagsCut([]string{"-a", "--transport", "dmsg", "a", "--", "--transport=x"})
	require.NoError(t, err)
	require.Equal(t, ownFlags{transport: "dmsg", transportSet: true}, own)
	require.Equal(t, []string{"-a", "a", "--", "--transport=x"}, rest)
	_, _, err = ownFlagsCut([]string{"--transport"})
	require.Error(t, err)
}
