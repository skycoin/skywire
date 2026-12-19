package cx

import (
	"fmt"
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-runtime-hostpath"
	hosttrace "github.com/skycoin/skycoin-cx/t1-cx-runtime-hosttrace"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// traceFileWriter writes the entries of a traced run to a file in the text
// form of hosttrace, one write per line, so the file may be opened for
// appending by another program of the run. It keeps the first write error
// and writes nothing after it.
type traceFileWriter struct {
	traceFileWriterFile     *os.File
	traceFileWriterSequence uint64
	traceFileWriterLine     []byte
	traceFileWriterError    error
}

func (writer *traceFileWriter) lineWrite() {
	if writer.traceFileWriterError == nil {
		_, writer.traceFileWriterError = writer.traceFileWriterFile.Write(writer.traceFileWriterLine)
	}
}

func (writer *traceFileWriter) TraceEntryWrite(entry *hosttrace.TraceEntry) {
	writer.traceFileWriterSequence++
	writer.traceFileWriterLine = hosttrace.TraceEntryTextAppend(writer.traceFileWriterLine[:0], writer.traceFileWriterSequence, entry)
	writer.lineWrite()
}

func (writer *traceFileWriter) TraceProgramRunWrite(run *hosttrace.TraceProgramRun) {
	writer.traceFileWriterSequence++
	writer.traceFileWriterLine = hosttrace.TraceProgramRunTextAppend(writer.traceFileWriterLine[:0], writer.traceFileWriterSequence, run)
	writer.lineWrite()
}

// traceStart traces the host commands and osproc runs of prgrm to the file
// that --trace names in traceText, when it is not empty. Without --trace
// nothing is wrapped, so the run is the same as before tracing existed.
func traceStart(prgrm *ast.CXProgram, traceText string) (stop func(), problem string) {
	if traceText == "" {
		return func() {}, ""
	}
	traceFile, err := hostpath.HostTraceFileNew(traceText)
	if err != nil {
		return nil, fmt.Sprintf("cannot open the --trace file: %v", err)
	}
	file, err := os.OpenFile(traceFile.Text(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Sprintf("cannot open the --trace file: %v", err)
	}
	writer := &traceFileWriter{traceFileWriterFile: file}
	if status, err := file.Stat(); err == nil && status.Size() == 0 {
		writer.traceFileWriterLine = append(writer.traceFileWriterLine[:0], hosttrace.TraceTextHeader...)
		writer.lineWrite()
	}
	prgrm.ProgramHostProvider = hosttrace.TraceProviderMake(prgrm.ProgramHostProviderOf(), writer)
	prgrm.ProgramOsprocTraceSink = writer
	return func() {
		prgrm.ProgramOsprocTraceSink = nil
		if err := file.Close(); err != nil && writer.traceFileWriterError == nil {
			writer.traceFileWriterError = err
		}
		if writer.traceFileWriterError == nil {
			return
		}
		if _, err := fmt.Fprintf(prgrm.ProgramStderrWriterOf(), "cannot write the --trace file: %v\n", writer.traceFileWriterError); err != nil {
			return
		}
	}, ""
}
