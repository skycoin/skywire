//go:build !js

package visor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	cx "github.com/skycoin/skycoin-cx/t11-cx-command-cx"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynet"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// serveCXProgram listens on loopback, prints its port, and greets every
// connection with "cx-ok", as a CX instance served with `serve add` does.
const serveCXProgram = `package main

import "sys/net"

var buffer [8]ui8

func main() { global buffer
	var listener i32 = net.TCPListen("127.0.0.1", 0)
	var handle i32
	var trigger i32
	var message i32
	var detail i32
	var queued i32
	var count i32
	var i i32
	for true {
		count = net.Update(20)
		for i = 0; i < count; i++ {
			handle, trigger, message, detail = net.ReadyNext()
			if trigger == net.TriggerListening {
				printf("listening %d\n", detail)
			}
			if trigger == net.TriggerAccepted {
				buffer[0] = 99UB
				buffer[1] = 120UB
				buffer[2] = 45UB
				buffer[3] = 111UB
				buffer[4] = 107UB
				buffer[5] = 10UB
				queued = net.Write(detail, buffer, 6)
			}
		}
	}
}
`

// serveCXRun starts serveCXProgram and returns its loopback address.
func serveCXRun(t *testing.T) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), "serve.cx")
	require.NoError(t, os.WriteFile(program, []byte(serveCXProgram), 0o600))
	ctx, cancel := context.WithCancel(context.Background())
	stdoutR, stdoutW := io.Pipe()
	done := make(chan int)
	go func() {
		done <- cx.ProgramRun([]string{"--enable=net", "--output-mode=instant", program}, cx.ProgramRunOptions{
			ProgramRunOptionsStdoutWriter: stdoutW,
			ProgramRunOptionsStderrWriter: stdoutW,
			ProgramRunOptionsStopContext:  ctx,
		})
		_ = stdoutW.Close() //nolint:errcheck
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	listening := regexp.MustCompile(`^listening (\d+)$`)
	scan := bufio.NewScanner(stdoutR)
	for scan.Scan() {
		if m := listening.FindStringSubmatch(scan.Text()); m != nil {
			go io.Copy(io.Discard, stdoutR) //nolint:errcheck
			port, err := strconv.Atoi(m[1])
			require.NoError(t, err)
			return fmt.Sprintf("127.0.0.1:%d", port)
		}
		t.Log(scan.Text())
	}
	t.Fatal("the CX program never listened")
	return ""
}

// TestSkyForwarding_ServeEntryWhitelistsCXProgram serves a CX program on
// loopback with a whitelisted serve entry: the listed key gets its greeting,
// another key gets nothing.
func TestSkyForwarding_ServeEntryWhitelistsCXProgram(t *testing.T) {
	const servedPort = 9100
	backend := serveCXRun(t)

	allowedPK, _ := cipher.GenerateKeyPair()
	otherPK, _ := cipher.GenerateKeyPair()
	serverPK, _ := cipher.GenerateKeyPair()
	v := &Visor{
		services:       NewServiceRegistry(),
		forwardedPorts: NewForwardedPorts(""),
		allowed:        allowedPortsState{ports: map[int]bool{}, mu: new(sync.RWMutex)},
	}
	require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{
		Port:      servedPort,
		Skynet:    true,
		ProxyAddr: backend,
		Whitelist: []cipher.PubKey{allowedPK},
	}))
	log := logging.MustGetLogger("skyfwd_serve_cx_test")

	greeting := func(clientPK cipher.PubKey) (string, error) {
		dialRemote := func() (net.Conn, error) {
			serverEnd, clientEnd := net.Pipe()
			go handleServerConn(log, &pkPipeConn{Conn: serverEnd, pk: clientPK}, v)
			return clientEnd, nil
		}
		probe, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		localPort := probe.Addr().(*net.TCPAddr).Port
		require.NoError(t, probe.Close())
		client := skynet.NewClient(logging.MustGetLogger("skynet_client_test"), serverPK, servedPort, localPort, dialRemote)
		go client.Serve()    //nolint:errcheck
		defer client.Close() //nolint:errcheck

		var local net.Conn
		require.Eventually(t, func() bool {
			local, err = net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
			return err == nil
		}, 5*time.Second, 20*time.Millisecond)
		defer local.Close() //nolint:errcheck
		require.NoError(t, local.SetDeadline(time.Now().Add(5*time.Second)))
		return bufio.NewReader(local).ReadString('\n')
	}

	line, err := greeting(allowedPK)
	require.NoError(t, err, "the whitelisted key did not reach the CX program")
	require.Equal(t, "cx-ok\n", line)

	line, err = greeting(otherPK)
	require.Error(t, err, "a key off the whitelist reached the CX program")
	require.Empty(t, line)
}
