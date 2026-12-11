// Package output writes the output of a vm run to the terminal in one of
// the output modes of decision D142. The machine appends every print to its
// own buffer, and a Writer takes that buffer at each hand off and flush. It
// uses only the standard library.
package output

import "io"

// ModeNames are the names --output-mode takes, by Mode.
var ModeNames = [ModeCount]ModeName{"batch", "instant", "thread"}

// writerWrite writes bytes now.
func writerWrite(writer *Writer, bytes []byte) {
	outWrite(writer.writerOut, bytes)
}

// outWrite writes bytes to out. A failed write is dropped, as cx drops a
// failed write to stdout.
func outWrite(out io.Writer, bytes []byte) {
	if len(bytes) == 0 {
		return
	}
	if _, err := out.Write(bytes); err != nil {
		return
	}
}

func writerQueue(writer *Writer, bytes []byte) {
	writer.writerRing.ringPush(bytes)
}

func writerQueueFlush(writer *Writer, bytes []byte) {
	writer.writerRing.ringPush(bytes)
	writer.writerRing.ringFlush()
}
