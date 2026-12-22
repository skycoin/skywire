//go:build !js

package commands

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// appNetServerProgram prints its port and sends back what it reads. Only a
// socket or a stop ends its wait.
const appNetServerProgram = `package main

import "sys/net"

var buffer [16]ui8

func main() { global buffer
	var listener i32 = net.TCPListen("127.0.0.1", 0)
	var handle i32
	var trigger i32
	var message i32
	var detail i32
	var length i32
	var count i32
	var i i32
	for true {
		count = net.Update(3600000)
		for i = 0; i < count; i++ {
			handle, trigger, message, detail = net.ReadyNext()
			if trigger == net.TriggerListening {
				printf("%d\n", detail)
			}
			if trigger == net.TriggerData {
				length = net.Read(handle, message, buffer, 0)
				length = net.Write(handle, buffer, length)
			}
		}
	}
}
`

// appNetClientProgram sends one byte to the port it is made for, prints the
// answer and ends.
const appNetClientProgram = `package main

import "sys/net"

var buffer [16]ui8

func main() { global buffer
	var client i32 = net.TCPDial("127.0.0.1", %d)
	var handle i32
	var trigger i32
	var message i32
	var detail i32
	var length i32
	var queued i32
	var count i32
	var i i32
	buffer[0] = 42UB
	for length == 0 {
		count = net.Update(1000)
		for i = 0; i < count; i++ {
			handle, trigger, message, detail = net.ReadyNext()
			if trigger == net.TriggerConnected {
				queued = net.Write(client, buffer, 1)
			}
			if trigger == net.TriggerData {
				length = net.Read(handle, message, buffer, 0)
			}
		}
	}
	printf("%%d\n", ui8.i32(buffer[0]))
}
`

// TestProgramRunUntilNetServerAndClient runs a CX server and CX clients that
// talk to it at the same time in this process, as two cx apps of a visor do.
// A client that ends leaves the server running, and a stop ends its wait.
func TestProgramRunUntilNetServerAndClient(t *testing.T) {
	const deadline = 20 * time.Second
	programStart := func(ctx context.Context, source string) (firstLine chan int, ended chan error) {
		program := filepath.Join(t.TempDir(), "net.cx")
		require.NoError(t, os.WriteFile(program, []byte(source), 0o600))
		firstLine, ended = make(chan int, 1), make(chan error, 1)
		reader, writer := io.Pipe()
		go func() {
			var number int
			if _, err := fmt.Fscan(bufio.NewReader(reader), &number); err == nil {
				firstLine <- number
			}
			io.Copy(io.Discard, reader) //nolint:errcheck,gosec
		}()
		go func() {
			err := programRunUntil(ctx, programArgsOutputInstant([]string{"--enable=net", program}), writer, io.Discard)
			writer.Close() //nolint:errcheck,gosec
			ended <- err
		}()
		return firstLine, ended
	}
	lineOf := func(firstLine chan int) int {
		select {
		case number := <-firstLine:
			return number
		case <-time.After(deadline):
			require.FailNow(t, "the program printed nothing")
			return 0
		}
	}
	endOf := func(ended chan error) {
		select {
		case err := <-ended:
			require.NoError(t, err)
		case <-time.After(deadline):
			require.FailNow(t, "the program did not end")
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serverLine, serverEnded := programStart(ctx, appNetServerProgram)
	port := lineOf(serverLine)
	for range 2 {
		clientLine, clientEnded := programStart(ctx, fmt.Sprintf(appNetClientProgram, port))
		require.Equal(t, 42, lineOf(clientLine))
		endOf(clientEnded)
	}
	require.Empty(t, serverEnded, "the server ended with a client")
	cancel()
	endOf(serverEnded)
}
