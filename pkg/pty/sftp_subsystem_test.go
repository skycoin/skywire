package pty

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/0magnet/sftp"
)

// TestMux_BackwardsCompat_RejectsUnknownURI checks that a server without SftpURI, here an
// empty mux, replies "invalid request".
func TestMux_BackwardsCompat_RejectsUnknownURI(t *testing.T) {
	mux := hostMux{}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close() //nolint:errcheck,gosec
	defer cliConn.Close() //nolint:errcheck,gosec

	go func() {
		_ = mux.ServeConn(context.Background(), srvConn) //nolint:errcheck
	}()

	if err := writeRequest(cliConn, SftpURI); err != nil {
		t.Fatalf("writeRequest: %v", err)
	}
	if err := readResponse(cliConn); err == nil {
		t.Fatalf("expected rejection from old server on SftpURI, got nil")
	}
}

// TestMux_SftpURI_DispatchedToConnHandler checks that the conn reaches the raw handler
// without net/rpc after the handshake.
func TestMux_SftpURI_DispatchedToConnHandler(t *testing.T) {
	mux := hostMux{}

	gotConn := make(chan struct{}, 1)
	handler := func(_ context.Context, _ *url.URL, c net.Conn) error {
		gotConn <- struct{}{}
		// Echo one round trip to show the conn is positioned just past the URI handshake.
		buf := make([]byte, 5)
		if _, err := io.ReadFull(c, buf); err != nil {
			return err
		}
		_, err := c.Write(buf)
		return err
	}
	if err := mux.HandleConn(SftpURI, handler); err != nil {
		t.Fatalf("HandleConn: %v", err)
	}

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close() //nolint:errcheck,gosec
	defer cliConn.Close() //nolint:errcheck,gosec

	go func() {
		_ = mux.ServeConn(context.Background(), srvConn) //nolint:errcheck
	}()

	if err := writeRequest(cliConn, SftpURI); err != nil {
		t.Fatalf("writeRequest: %v", err)
	}
	if err := readResponse(cliConn); err != nil {
		t.Fatalf("readResponse: %v", err)
	}

	select {
	case <-gotConn:
	case <-time.After(2 * time.Second):
		t.Fatalf("conn handler never fired")
	}

	if _, err := cliConn.Write([]byte("hello")); err != nil {
		t.Fatalf("client write: %v", err)
	}
	echo := make([]byte, 5)
	if _, err := io.ReadFull(cliConn, echo); err != nil {
		t.Fatalf("client read: %v", err)
	}
	if string(echo) != "hello" {
		t.Fatalf("echo mismatch: got %q want %q", echo, "hello")
	}
}

// TestSftpSubsystem_EndToEnd runs a Stat through the mux, which catches the handshake reader
// consuming the first sftp bytes.
func TestSftpSubsystem_EndToEnd(t *testing.T) {
	mux := hostMux{}

	// Stands in for handleSftp without a *Host, which needs a dmsg.Client.
	if err := mux.HandleConn(SftpURI, func(_ context.Context, _ *url.URL, c net.Conn) error {
		srv, err := sftp.NewServer(c)
		if err != nil {
			return err
		}
		err = srv.Serve()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("HandleConn: %v", err)
	}

	srvConn, cliConn := net.Pipe()

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = mux.ServeConn(context.Background(), srvConn) //nolint:errcheck
	}()

	saved := sftpHandshakeTimeout
	sftpHandshakeTimeout = 100 * time.Millisecond
	defer func() { sftpHandshakeTimeout = saved }()
	if _, err := OpenSftpConn(cliConn); err != nil {
		t.Fatalf("OpenSftpConn: %v", err)
	}
	// The handshake deadline must not outlive the handshake.
	time.Sleep(2 * sftpHandshakeTimeout)

	sc, err := sftp.NewClientPipe(cliConn, cliConn)
	if err != nil {
		t.Fatalf("sftp.NewClientPipe: %v", err)
	}

	fi, err := sc.Stat("/")
	if err != nil {
		t.Fatalf("sftp.Stat /: %v", err)
	}
	if !fi.IsDir() {
		t.Fatalf("expected / to be a directory, got %v", fi.Mode())
	}

	if err := sc.Close(); err != nil {
		t.Fatalf("sftp client close: %v", err)
	}
	_ = cliConn.Close() //nolint:errcheck
	_ = srvConn.Close() //nolint:errcheck

	select {
	case <-serveDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("mux.ServeConn never returned after client close")
	}
}

// TestOpenSftpConn_SilentPeerTimesOut checks that a peer which accepts the
// stream and reads the request but never answers fails the handshake.
func TestOpenSftpConn_SilentPeerTimesOut(t *testing.T) {
	saved := sftpHandshakeTimeout
	sftpHandshakeTimeout = 200 * time.Millisecond
	defer func() { sftpHandshakeTimeout = saved }()

	client, server := net.Pipe()
	defer client.Close()                               //nolint:errcheck
	defer server.Close()                               //nolint:errcheck
	go func() { _, _ = io.Copy(io.Discard, server) }() //nolint:errcheck

	done := make(chan error, 1)
	go func() {
		_, err := OpenSftpConn(client)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("want a deadline error, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenSftpConn waited on a silent peer")
	}
}
