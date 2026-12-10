package agenttrace

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// textHeader starts the text trace of cx, hosttrace.TraceTextHeader of
// skycoin-cx.
const textHeader = "# cx host trace 1"

// The open modes of a FileOpen, hostcommand.CommandFileOpenMode* of
// skycoin-cx.
const (
	textOpenModeRead   = 1
	textOpenModeCreate = 2
)

// textFile is a file the run holds open, whose commands fold into one
// event at its close.
type textFile struct {
	event   Event
	mode    int
	read    int64
	written int64
}

// TextEventsRead reads the text trace of cx --trace into events. The
// commands on one open file fold into one event at its close: a write
// with its delta for a file the run created or wrote, otherwise a read.
// A file still open at the end of the trace gives an open event.
func TextEventsRead(r io.Reader) ([]Event, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1<<16), 1<<30)
	var events []Event
	open := map[string]*textFile{}
	var openOrder []string
	lineIndex := 0
	for scanner.Scan() {
		lineIndex++
		line := scanner.Text()
		if lineIndex == 1 {
			if line != textHeader {
				return nil, fmt.Errorf("line 1 is %q, not %q", line, textHeader)
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		for i := range fields {
			fields[i] = TapeUnescape(fields[i])
		}
		switch {
		case fields[0] == "proc" && len(fields) == 10:
			runError, _ := strconv.Atoi(fields[4])
			exitCode, _ := strconv.Atoi(fields[5])
			event := textTimes(Event{Kind: KindProc, Source: SourceCx, Command: fields[6], Directory: fields[7], RunError: runError, ExitCode: exitCode, Output: fields[8], Stderr: fields[9]}, fields)
			events = append(events, event)
		case fields[0] == "file" && (len(fields) == 10 || len(fields) == 13):
			code, _ := strconv.Atoi(fields[5])
			fileDescriptorText := fields[6]
			mode, _ := strconv.Atoi(fields[7])
			count, _ := strconv.ParseInt(fields[8], 10, 64)
			event := textTimes(Event{Kind: KindFile, Source: SourceCx, Code: code, Path: fields[9], Bytes: count}, fields)
			kind := fields[4]
			if fileDescriptorText == "-" {
				event.Operation = textOperation(kind)
				events = append(events, event)
				continue
			}
			file := open[fileDescriptorText]
			switch {
			case kind == "FileOpen" && code == 0:
				event.Operation = FileOperationOpen
				open[fileDescriptorText] = &textFile{event: event, mode: mode}
				openOrder = append(openOrder, fileDescriptorText)
			case file == nil:
				event.Operation = textOperation(kind)
				events = append(events, event)
			case kind == "FileRead":
				file.read += count
			case kind == "FileWrite":
				file.written += count
			case kind == "FileClose":
				folded := file.event
				folded.DurationNano = event.StartNano + event.DurationNano - folded.StartNano
				switch {
				case len(fields) == 13:
					folded.Operation, folded.Bytes = FileOperationWrite, file.written
					folded.BeforeFound = fields[10] == "true"
					folded.Delta = Delta(fields[11], fields[12])
					folded.ContentBefore, folded.ContentAfter = fields[11], fields[12]
				case file.read > 0 || file.mode == textOpenModeRead:
					folded.Operation, folded.Bytes = FileOperationRead, file.read
				default:
					folded.Operation, folded.Bytes = FileOperationClose, file.written
				}
				events = append(events, folded)
				delete(open, fileDescriptorText)
			}
		default:
			return events, fmt.Errorf("line %d is not a file or proc line of the cx text trace", lineIndex)
		}
	}
	for _, fileDescriptorText := range openOrder {
		if file := open[fileDescriptorText]; file != nil {
			events = append(events, file.event)
			delete(open, fileDescriptorText)
		}
	}
	return events, scanner.Err()
}

// textTimes sets the time of event from the start and duration fields.
func textTimes(event Event, fields []string) Event {
	event.StartNano, _ = strconv.ParseInt(fields[2], 10, 64)
	event.DurationNano, _ = strconv.ParseInt(fields[3], 10, 64)
	return event
}

// textOperation is the file operation of a command kind of skycoin-cx.
func textOperation(kind string) string {
	switch kind {
	case "FileOpen":
		return FileOperationOpen
	case "FileClose":
		return FileOperationClose
	case "FileRead":
		return FileOperationRead
	case "FileWrite":
		return FileOperationWrite
	case "FileSeek":
		return FileOperationSeek
	case "FileSync":
		return FileOperationSync
	case "FileRemove":
		return FileOperationDelete
	case "DirectoryTreeCreate":
		return FileOperationMkdir
	case "DirectoryTreeRemove":
		return FileOperationRmdir
	case "DirectoryEntriesRead":
		return FileOperationList
	case "WorkingDirectoryRead":
		return FileOperationDirectory
	}
	return strings.ToLower(kind)
}

var tapeEscapeReplacer = strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\t", `\t`, "\r", `\r`)

// TapeEscape writes the \\, \n, \t and \r escapes of a field of a tape,
// the inverse of TapeUnescape.
func TapeEscape(field string) string {
	return tapeEscapeReplacer.Replace(field)
}

// TapeUnescape undoes the \n, \t, \r and \\ escapes of a field of a tape
// or of the text trace of cx.
func TapeUnescape(field string) string {
	if !strings.Contains(field, `\`) {
		return field
	}
	var builder strings.Builder
	for i := 0; i < len(field); i++ {
		if field[i] != '\\' || i+1 == len(field) {
			builder.WriteByte(field[i])
			continue
		}
		i++
		switch field[i] {
		case 'n':
			builder.WriteByte('\n')
		case 't':
			builder.WriteByte('\t')
		case 'r':
			builder.WriteByte('\r')
		default:
			builder.WriteByte(field[i])
		}
	}
	return builder.String()
}
