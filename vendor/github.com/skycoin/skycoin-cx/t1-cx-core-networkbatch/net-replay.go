// VIOLATION HOST-045: F, reads the record file outside the sandbox. It moves to cx-host.

package networkbatch

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-textsections"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
)

// netReplay is a loaded record and the next update to show.
type netReplay struct {
	replayUpdates []netReplayUpdate
	replayEntries []NetEntry
	replayNext    int
	// replaySockets are made at load for the accepted entries, so a replayed
	// update allocates nothing.
	replaySockets []netSocket
	replayFile    hostpath.NetReplayRecordFile
}

// replayLoad reads the record recordFile.
func (replay *netReplay) replayLoad(recordFile hostpath.NetReplayRecordFile) error {
	recordPathText := recordFile.Text()
	content, err := os.ReadFile(recordPathText)
	if err != nil {
		return err
	}
	*replay = netReplay{replayFile: recordFile}
	sections, err := textsections.TextSectionsRead(content)
	if err != nil {
		return fmt.Errorf("%s: %w", recordPathText, err)
	}
	format, found := textsections.TextSectionFind(sections, "format")
	if !found || len(format.TextSectionEntries) != 1 || format.TextSectionEntries[0].TextSectionEntryText != textsections.TextSectionEntryLineText(strconv.Itoa(NetReplayFormatVersion)) {
		return fmt.Errorf("%s: not a net replay record of format %d", recordPathText, NetReplayFormatVersion)
	}
	updates, _ := textsections.TextSectionFind(sections, "updates")
	accepted := 0
	for _, line := range updates.TextSectionEntries {
		fail := func(problem string) error {
			return fmt.Errorf("%s:%d: %s: %q", recordPathText, line.TextSectionEntryLine, problem, line.TextSectionEntryText)
		}
		fields := strings.SplitN(string(line.TextSectionEntryText), " ", 6)
		switch {
		case fields[0] == "u" && len(fields) == 3:
			updateCount, numberErr := strconv.Atoi(fields[1])
			clock, clockErr := strconv.ParseInt(fields[2], 10, 64)
			if numberErr != nil || clockErr != nil || updateCount != len(replay.replayUpdates)+1 {
				return fail("bad update line")
			}
			replay.replayUpdates = append(replay.replayUpdates, netReplayUpdate{updateClock: clock, updateFirst: len(replay.replayEntries)})
		case fields[0] == "e" && len(fields) == 6 && len(replay.replayUpdates) > 0:
			var entry NetEntry
			var values [3]int64
			for i := range values {
				fieldValue, valueErr := strconv.ParseInt(fields[1+i], 10, 32)
				if valueErr != nil {
					return fail("bad entry number")
				}
				values[i] = fieldValue
			}
			entry.EntrySocketIndex, entry.EntryTrigger, entry.EntryDetail = int32(values[0]), NetTrigger(values[1]), int32(values[2])
			if entry.EntrySocketIndex <= 0 || entry.EntrySocketIndex >= NetSocketCountMax || entry.EntryTrigger <= NetTriggerNone || entry.EntryTrigger >= NetTriggerCount {
				return fail("bad handle or trigger")
			}
			if fields[4] != "-" {
				address, addressErr := netip.ParseAddrPort(fields[4])
				if addressErr != nil {
					return fail("bad peer address")
				}
				entry.entryAddress = address
			}
			if fields[5] != "-" {
				payload, payloadErr := strconv.Unquote(fields[5])
				if payloadErr != nil || entry.EntryTrigger != NetTriggerReceived || len(payload) != int(entry.EntryDetail) {
					return fail("bad payload")
				}
				entry.entryPayload = []byte(payload)
				entry.entrySizeBytes = int32(len(payload))
			}
			if entry.EntryTrigger == NetTriggerAccepted {
				accepted++
			}
			replay.replayEntries = append(replay.replayEntries, entry)
			replay.replayUpdates[len(replay.replayUpdates)-1].updateCount++
		default:
			return fail("not an update or entry line")
		}
	}
	replay.replaySockets = make([]netSocket, accepted)
	for i := range replay.replaySockets {
		replay.replaySockets[i] = netSocket{socketKind: netSocketKindTCPStream, socketQuit: make(chan struct{})}
	}
	return nil
}

// replayUpdate shows the next update of the record and returns its entry
// count, or -1 when the record has no more updates.
func (replay *netReplay) replayUpdate(s *NetState) int32 {
	s.netBatchCount, s.netBatchNext = 0, 0
	s.netSendFlush()
	if replay.replayNext >= len(replay.replayUpdates) {
		return -1
	}
	update := replay.replayUpdates[replay.replayNext]
	replay.replayNext++
	s.netClockMilliseconds = update.updateClock
	entries := replay.replayEntries[update.updateFirst : update.updateFirst+update.updateCount]
	for i := range entries {
		entry := entries[i]
		if entry.EntryTrigger == NetTriggerAccepted && entry.EntryDetail > 0 && entry.EntryDetail < NetSocketCountMax && s.netSockets[entry.EntryDetail] == nil && len(replay.replaySockets) > 0 {
			accepted := &replay.replaySockets[0]
			replay.replaySockets = replay.replaySockets[1:]
			accepted.socketIndex = entry.EntryDetail
			s.netSockets[entry.EntryDetail] = accepted
		}
		entry.entrySocket = s.netSockets[entry.EntrySocketIndex]
		if entry.entrySocket == nil {
			// The record does not belong to this program.
			return -1
		}
		s.netEntryAdd(entry)
	}
	s.netBatchFinish()
	return int32(s.netBatchCount)
}
