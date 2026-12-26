//go:build !windows && !(js && wasm)

package pty

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

func TestRunAsResolveOwnUserNeedsNoSwitch(t *testing.T) {
	current, err := user.Current()
	require.NoError(t, err)
	resolved, err := runAsResolve(current.Username)
	require.NoError(t, err)
	require.Nil(t, resolved)
	resolved, err = runAsResolve("")
	require.NoError(t, err)
	require.Nil(t, resolved)
}

func TestRunAsResolveRefusedWithoutRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root, which may switch users")
	}
	current, err := user.Current()
	require.NoError(t, err)
	if current.Username == "root" {
		t.Skip("no other user to ask for")
	}
	_, err = runAsResolve("root")
	require.Error(t, err)

	// A key whose user cannot be had is refused everything.
	pk, _ := cipher.GenerateKeyPair()
	h := NewHost(nil, nil)
	require.Error(t, h.KeyAccessSet([]KeyAccess{{PK: pk, User: "root"}}))
	require.ErrorIs(t, h.keyAccessShellRefusal(pk), errKeyAccessRefused)
	_, err = h.keyRunAs(pk, "")
	require.ErrorIs(t, err, errKeyAccessRefused)
}

func TestRunAsApplySetsCredentialAndEnv(t *testing.T) {
	home := t.TempDir()
	r := &runAs{name: "alice", home: home, uid: 1234, gid: 1235, groups: []uint32{1235, 27}}
	cmd := exec.Command("/bin/true")
	cmd.Env = []string{"HOME=/root", "USER=root", "PATH=/bin"}
	r.apply(cmd)
	require.Equal(t, uint32(1234), cmd.SysProcAttr.Credential.Uid)
	require.Equal(t, uint32(1235), cmd.SysProcAttr.Credential.Gid)
	require.Equal(t, []uint32{1235, 27}, cmd.SysProcAttr.Credential.Groups)
	require.Equal(t, home, cmd.Dir)
	require.ElementsMatch(t, []string{"HOME=" + home, "USER=alice", "LOGNAME=alice", "SHELL=/bin/sh", "PATH=/bin"}, cmd.Env)
	var none *runAs
	plain := exec.Command("/bin/true")
	none.apply(plain)
	require.Nil(t, plain.SysProcAttr)
}

// TestSftpChildHelper is the child of TestSftpChildServe; it skips otherwise.
func TestSftpChildHelper(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 || args[0] != "sftp-child" {
		t.Skip("only runs as the child of TestSftpChildServe")
	}
	root := ""
	if len(args) == 3 && args[1] == "--root" {
		root = args[2]
	}
	err := SftpServe(context.Background(), stdioTestPipe{Reader: os.Stdin, Writer: os.Stdout}, root)
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

type stdioTestPipe struct {
	io.Reader
	io.Writer
}

func (stdioTestPipe) Close() error { return os.Stdout.Close() }

// TestSftpChildServe serves sftp from a child process limited to a folder.
func TestSftpChildServe(t *testing.T) {
	rootPath := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(rootPath, "inside.txt"), []byte("inside"), 0o600))
	h := NewHost(nil, nil)
	h.SftpChildCommandSet([]string{os.Args[0], "-test.run=^TestSftpChildHelper$", "--", "sftp-child"})

	serverConn, clientConn := net.Pipe()
	served := make(chan error, 1)
	go func() {
		served <- h.sftpChildServe(context.Background(), logging.MustGetLogger("test"), serverConn, rootPath, nil)
	}()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	require.NoError(t, err)
	file, err := client.Open("/inside.txt")
	require.NoError(t, err)
	content, err := io.ReadAll(file)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.Equal(t, "inside", string(content))
	_, err = client.Open("/../" + filepath.Base(rootPath) + "/../etc/passwd")
	require.Error(t, err)
	require.NoError(t, client.Close())
	require.NoError(t, <-served)
}

// TestRunAsSwitchesUser runs as root with SKYWIRE_PTY_RUNAS_USER naming
// another account, for example in a container. Elsewhere it skips.
func TestRunAsSwitchesUser(t *testing.T) {
	name := os.Getenv("SKYWIRE_PTY_RUNAS_USER")
	if name == "" || os.Geteuid() != 0 {
		t.Skip("needs root and SKYWIRE_PTY_RUNAS_USER")
	}
	account, err := user.Lookup(name)
	require.NoError(t, err)
	r, err := runAsResolve(name)
	require.NoError(t, err)
	require.NotNil(t, r)

	var resp CommandExecResult
	require.NoError(t, (&LocalPtyGateway{runAs: r}).Exec(&CommandExecReq{Name: "id", Arg: []string{"-u"}}, &resp))
	require.Equal(t, account.Uid+"\n", string(resp.Stdout))

	shell := NewPty()
	shell.runAsSet(r)
	require.NoError(t, shell.Start("/bin/sh", []string{"-c", "id -u; stat -c %u $(tty); echo $HOME"}, nil, nil))
	out, _ := io.ReadAll(shell.pty) //nolint:errcheck // EIO at the end of a pty
	require.Equal(t, account.Uid+"\r\n"+account.Uid+"\r\n"+account.HomeDir+"\r\n", string(out))

	shared, err := os.MkdirTemp("/tmp", "runas")
	require.NoError(t, err)
	require.NoError(t, os.Chmod(shared, 0o777)) //nolint:gosec // the switched user writes here
	require.NoError(t, os.WriteFile(filepath.Join(shared, "root-only"), []byte("x"), 0o600))
	h := NewHost(nil, nil)
	h.SftpChildCommandSet([]string{os.Args[0], "-test.run=^TestSftpChildHelper$", "--", "sftp-child"})
	serverConn, clientConn := net.Pipe()
	served := make(chan error, 1)
	go func() {
		served <- h.sftpChildServe(context.Background(), logging.MustGetLogger("test"), serverConn, shared, r)
	}()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	require.NoError(t, err)
	written, err := client.Create("/made")
	require.NoError(t, err)
	require.NoError(t, written.Close())
	_, err = client.Open("/root-only")
	require.Error(t, err, "the switched user must not read a root-only file")
	require.NoError(t, client.Close())
	require.NoError(t, <-served)
	info, err := os.Stat(filepath.Join(shared, "made"))
	require.NoError(t, err)
	require.Equal(t, account.Uid, fmt.Sprint(info.Sys().(*syscall.Stat_t).Uid))
}

// execOverMux runs `id <flag>` on a host for pk, asking for remoteUser.
func execOverMux(t *testing.T, h *Host, pk cipher.PubKey, remoteUser, flag string) (string, error) {
	t.Helper()
	cli := DefaultCLI()
	cli.RemoteUser = remoteUser
	resp, err := cli.ExecRemoteConn(sftpOverMux(t, dmsgEndpoints(h), pk), &CommandExecReq{Name: "id", Arg: []string{flag}})
	if err != nil {
		return "", err
	}
	return string(resp.Stdout), nil
}

func TestRemoteUserExecOverMux(t *testing.T) {
	current, err := user.Current()
	require.NoError(t, err)
	pk, _ := cipher.GenerateKeyPair()
	h := NewHost(nil, nil)
	out, err := execOverMux(t, h, pk, current.Username, "-un")
	require.NoError(t, err)
	require.Equal(t, current.Username+"\n", out)
	if current.Username != "root" {
		_, err = execOverMux(t, h, pk, "root", "-un")
		require.ErrorContains(t, err, `refused to serve this key as user "root"`)
	}
}

// TestRemoteUserSwitchesUser runs as root with SKYWIRE_PTY_RUNAS_USER, as
// TestRunAsSwitchesUser does. A key whose entry lists that user may ask for
// it, and no other.
func TestRemoteUserSwitchesUser(t *testing.T) {
	name := os.Getenv("SKYWIRE_PTY_RUNAS_USER")
	if name == "" || os.Geteuid() != 0 {
		t.Skip("needs root and SKYWIRE_PTY_RUNAS_USER")
	}
	account, err := user.Lookup(name)
	require.NoError(t, err)
	pk, _ := cipher.GenerateKeyPair()
	h := NewHost(nil, nil)
	require.NoError(t, h.KeyAccessSet([]KeyAccess{{PK: pk, Users: []string{name}}}))
	out, err := execOverMux(t, h, pk, name, "-u")
	require.NoError(t, err)
	require.Equal(t, account.Uid+"\n", out)
	out, err = execOverMux(t, h, pk, "", "-u")
	require.NoError(t, err)
	require.Equal(t, "0\n", out, "without --remote-user the key keeps the visor's user")
	_, err = execOverMux(t, h, pk, "daemon", "-u")
	require.Error(t, err)

	// A key limited to a user may not ask for root.
	limited, _ := cipher.GenerateKeyPair()
	require.NoError(t, h.KeyAccessSet([]KeyAccess{{PK: limited, User: name}}))
	_, err = execOverMux(t, h, limited, "root", "-u")
	require.Error(t, err)
	out, err = execOverMux(t, h, limited, "", "-u")
	require.NoError(t, err)
	require.Equal(t, account.Uid+"\n", out)
}
