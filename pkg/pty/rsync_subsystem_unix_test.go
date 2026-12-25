//go:build !windows && !(js && wasm)

// Package pty pkg/pty/rsync_subsystem_unix_test.go c3-vis-pty
package pty

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestRsyncChildHelper is not a test: the host in TestRsyncOverMux starts it
// as its rsync child. It answers with its arguments, the request and the bytes.
func TestRsyncChildHelper(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 || args[0] != "rsync-child" {
		t.Skip("only runs as a child")
	}
	stream, request, err := AcceptRsync(stdioTestPipe{Reader: os.Stdin, Writer: os.Stdout})
	if err != nil {
		os.Exit(1)
	}
	received, _ := io.ReadAll(stream)                                                     //nolint:errcheck
	_, _ = fmt.Fprintf(stream, "%v %v %d", request.Options, request.Paths, len(received)) //nolint:errcheck
	_, _ = fmt.Fprintf(stream.Messages(), "args %s\x1b[2J\n", strings.Join(args, " "))    //nolint:errcheck
	if stream.Finish(errors.New("told")) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestRsyncOverMux(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	h := NewHost(nil, nil)
	request := RsyncRequest{Options: []string{"--server"}, Paths: []string{"a b", "c"}}

	// Without a child command the host refuses before it accepts.
	_, err := OpenRsyncConn(sftpOverMux(t, dmsgEndpoints(h), pk), "", request, io.Discard)
	require.ErrorContains(t, err, "refused rsync")

	h.RsyncChildCommandSet([]string{os.Args[0], "-test.run=^TestRsyncChildHelper$", "--", "rsync-child"})
	root := t.TempDir()
	require.NoError(t, h.KeyAccessSet([]KeyAccess{{PK: pk, Root: root}}))
	var messages bytes.Buffer
	stream, err := OpenRsyncConn(sftpOverMux(t, dmsgEndpoints(h), pk), "", request, &messages)
	require.NoError(t, err)
	sent := bytes.Repeat([]byte("0123456789"), 100_000)
	for rest := sent; len(rest) > 0; rest = rest[min(len(rest), 7777):] {
		_, err := stream.Write(rest[:min(len(rest), 7777)])
		require.NoError(t, err)
	}
	// The child answers when it has the end of the client, which Finish sends.
	require.ErrorContains(t, stream.Finish(nil), "told")
	require.Contains(t, messages.String(), "--root "+root)
	require.NotContains(t, messages.String(), "\x1b")

	_, err = OpenRsyncConn(sftpOverMux(t, dmsgEndpoints(h), pk), "no-such-user", request, io.Discard)
	require.ErrorContains(t, err, `as user "no-such-user"`)
}
