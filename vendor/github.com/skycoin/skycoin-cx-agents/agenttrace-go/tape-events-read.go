package agenttrace

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

// TapeEventsRead reads the tape of a recorded run of agent into events.
// Every record of a tape is a call of the agent's wrapper layer, the
// boundary between the port and its host: an inbound message starts a run
// event, a net-request and its net-reply give an llm event and its tool
// events, a tool-run gives a proc event, and the file records give file
// events, a write or append with its delta against the content the tape
// last showed for the path. A tape has no clock of its own, so the events
// have no times. Clock and inbound-end records give no event.
func TapeEventsRead(r io.Reader, agent string) ([]Event, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1<<16), 1<<30)
	tracer := ExchangeTracerMake(SourceTape)
	var events []Event
	contents := map[string]string{}
	found := map[string]bool{}
	var request []string
	var images []Image
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "\t")
		for i := range fields {
			fields[i] = TapeUnescape(fields[i])
		}
		switch fields[0] {
		case "inbound":
			events = append(events, Event{Kind: KindRun, Source: SourceTape, Agent: agent, Mode: "replay", Task: fields[len(fields)-1]})
		case "net-image":
			if len(fields) == 5 {
				imageSizeBytes, _ := strconv.Atoi(fields[3])
				images = append(images, Image{Path: fields[1], SHA256: fields[2], Bytes: imageSizeBytes, MediaType: fields[4]})
			}
		case "net-request":
			if len(fields) == 3 {
				request = fields
			}
		case "net-reply":
			if len(fields) != 3 || request == nil {
				continue
			}
			status, _ := strconv.Atoi(fields[1])
			events = append(events, tracer.ExchangeEvents(Exchange{URL: request[1], Request: []byte(request[2]), Status: status, Reply: []byte(fields[2]), Images: images})...)
			request, images = nil, nil
		case "tool-run":
			if len(fields) == 4 {
				events = append(events, Event{Kind: KindProc, Source: SourceTape, Command: "tool " + fields[1] + " " + fields[2], Output: fields[3]})
			}
		case "file-read":
			if len(fields) != 4 {
				continue
			}
			event := Event{Kind: KindFile, Source: SourceTape, Operation: FileOperationRead, Path: fields[1]}
			if fields[2] == "found" {
				event.Bytes = int64(len(fields[3]))
				contents[fields[1]], found[fields[1]] = fields[3], true
			} else {
				event.Code = 1
				contents[fields[1]], found[fields[1]] = "", false
			}
			events = append(events, event)
		case "file-write", "file-append":
			if len(fields) < 3 {
				continue
			}
			path, content := fields[1], fields[2]
			event := Event{Kind: KindFile, Source: SourceTape, Operation: FileOperationWrite, Path: path, Bytes: int64(len(content)), BeforeFound: found[path]}
			after := content
			if fields[0] == "file-append" {
				event.Operation, after = FileOperationAppend, contents[path]+content
			}
			if len(fields) == 4 && fields[3] != "ok" {
				event.Code = 1
			} else {
				event.Delta = Delta(contents[path], after)
				contents[path], found[path] = after, true
			}
			events = append(events, event)
		case "dir-list":
			if len(fields) == 4 {
				event := Event{Kind: KindFile, Source: SourceTape, Operation: FileOperationList, Path: fields[1], Bytes: int64(len(fields[3]))}
				if fields[2] != "ok" {
					event.Code = 1
				}
				events = append(events, event)
			}
		}
	}
	events = append(events, tracer.ExchangeFinish()...)
	for i := range events {
		events[i].Sequence = i + 1
	}
	return events, scanner.Err()
}
