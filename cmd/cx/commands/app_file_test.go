//go:build !js

package commands

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// appFileReaderProgram waits for the file ready to have content and prints it. It
// holds a file of its own open meanwhile, handle 0 as in any program.
const appFileReaderProgram = `package main

import "sys/os"
import "sys/string"

func main() {
	var own i32 = os.Create("reader")
	var text str
	var ok bool
	for string.ByteLength(text) == 0 {
		text, ok = os.ReadAllText("ready")
	}
	printf("%d %s %v\n", own, text, os.WriteStr(own, "held") && os.Close(own))
}
`

// appFileWriterProgram writes the byte 42, a star, to the file ready and ends
// with it left open.
const appFileWriterProgram = `package main

import "sys/os"

func main() {
	var own i32 = os.Create("ready")
	printf("%d %v\n", own, os.WriteUI8(own, 42UB))
}
`

// TestProgramRunUntilFilePrograms runs two CX programs that use files at the
// same time in this process. The first ends only after the second ran, and
// keeps its open file when the second ends.
func TestProgramRunUntilFilePrograms(t *testing.T) {
	sandbox, sources := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	programRun := func(name, source string) (string, error) {
		program := filepath.Join(sources, name)
		if err := os.WriteFile(program, []byte(source), 0o600); err != nil {
			return "", err
		}
		var output bytes.Buffer
		err := programRunUntil(ctx, programArgsOutputInstant([]string{"--enable=file", "--sandbox=" + sandbox, program}), &output, &output)
		return output.String(), err
	}

	var readerOutput string
	var readerError error
	readerEnded := make(chan struct{})
	go func() {
		defer close(readerEnded)
		readerOutput, readerError = programRun("reader.cx", appFileReaderProgram)
	}()
	for started := false; !started; {
		select {
		case <-readerEnded:
			require.FailNow(t, "the reader ended before the writer ran", "%v %s", readerError, readerOutput)
		case <-time.After(10 * time.Millisecond):
			_, err := os.Stat(filepath.Join(sandbox, "reader"))
			started = err == nil
		}
	}

	writerOutput, err := programRun("writer.cx", appFileWriterProgram)
	require.NoError(t, err)
	require.Equal(t, "0 true\n", writerOutput)
	<-readerEnded
	require.NoError(t, readerError)
	require.Equal(t, "0 * true\n", readerOutput)
}
