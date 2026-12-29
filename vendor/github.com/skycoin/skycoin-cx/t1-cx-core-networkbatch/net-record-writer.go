// VIOLATION HOST-044: F, creates the record file outside the sandbox. It moves to cx-host.

package networkbatch

import (
	"bufio"
	"fmt"
	"os"
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
)

// The replay record is a text sections file, see docs/Networking.md. The
// updates section has one line per update, `u number clock`, and after it
// one line per entry of its batch, `e handle trigger detail peer payload`.
// The peer is the UDP address of a data entry or -, and the payload is the
// quoted bytes of a data entry or -.

// netRecordWriter writes the record of a live run, one flushed update at a
// time, so an exit at any point leaves the updates before it.
type netRecordWriter struct {
	recordFile    *os.File
	recordWriter  *bufio.Writer
	recordLine    []byte
	recordPayload []byte
}

// recordOpen creates the record recordFile and writes its header.
func (record *netRecordWriter) recordOpen(recordFile hostpath.NetReplayRecordFile) error {
	file, err := os.Create(recordFile.Text())
	if err != nil {
		return err
	}
	record.recordFile = file
	record.recordWriter = bufio.NewWriterSize(file, 64<<10)
	record.recordLine = make([]byte, 0, 4*NetRingSizeBytes+256)
	record.recordPayload = make([]byte, NetRingSizeBytes)
	fmt.Fprintf(record.recordWriter, "# CX net replay record, see docs/Networking.md.\n[format] version\n%d\n\n[updates] kind fields\n", NetReplayFormatVersion)
	return record.recordWriter.Flush()
}

// recordClose flushes and closes the record.
func (record *netRecordWriter) recordClose() {
	if record.recordFile == nil {
		return
	}
	record.recordWriter.Flush()
	record.recordFile.Close()
	*record = netRecordWriter{}
}

// recordUpdate writes update updateCount with its clock reading and entries.
func (record *netRecordWriter) recordUpdate(updateCount int64, clock int64, entries []NetEntry) {
	line := append(record.recordLine[:0], "u "...)
	line = strconv.AppendInt(line, updateCount, 10)
	line = append(line, ' ')
	line = strconv.AppendInt(line, clock, 10)
	line = append(line, '\n')
	record.recordWriter.Write(line)
	for i := range entries {
		entry := &entries[i]
		line = append(line[:0], "e "...)
		line = strconv.AppendInt(line, int64(entry.EntrySocketIndex), 10)
		line = append(line, ' ')
		line = strconv.AppendInt(line, int64(entry.EntryTrigger), 10)
		line = append(line, ' ')
		line = strconv.AppendInt(line, int64(entry.EntryDetail), 10)
		line = append(line, ' ')
		if entry.entryAddress.IsValid() {
			line = entry.entryAddress.AppendTo(line)
		} else {
			line = append(line, '-')
		}
		line = append(line, ' ')
		if entry.EntryTrigger == NetTriggerReceived {
			payload := record.recordPayload[:entry.entrySizeBytes]
			netRingCopy(payload, entry.entrySocket.socketRing, int(entry.entryOffset))
			line = netPayloadQuote(line, payload)
		} else {
			line = append(line, '-')
		}
		line = append(line, '\n')
		record.recordWriter.Write(line)
	}
	record.recordLine = line
	record.recordWriter.Flush()
}
