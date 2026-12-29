package output

import "io"

// Writer writes the output of one run. Its hand off and flush are bound to
// the mode when it is made, so no call tests the mode.
type Writer struct {
	writerOut     io.Writer
	writerRing    *ring
	writerHandOff func(writer *Writer, bytes []byte)
	writerFlush   func(writer *Writer, bytes []byte)
}

// WriterNew returns a writer of out in mode. ModeThread starts the writing
// thread, and a build with one thread writes as ModeInstant instead, see
// ThreadAvailable.
func WriterNew(out io.Writer, mode Mode) *Writer {
	writer := &Writer{writerOut: out, writerHandOff: writerWrite, writerFlush: writerWrite}
	if mode == ModeThread && ThreadAvailable {
		writer.writerRing = ringStart(out)
		writer.writerHandOff = writerQueue
		writer.writerFlush = writerQueueFlush
	}
	return writer
}

// WriterHandOff takes the bytes of the prints since the last hand off.
func (writer *Writer) WriterHandOff(bytes []byte) {
	writer.writerHandOff(writer, bytes)
}

// WriterFlush takes the remaining bytes and returns once every byte taken
// so far is written.
func (writer *Writer) WriterFlush(bytes []byte) {
	writer.writerFlush(writer, bytes)
}
