package hostrecord

import (
	"fmt"
	"strconv"
	"strings"

	textsections "github.com/skycoin/skycoin-cx/t0-cx-core-textsections"
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
)

// RecordText returns record in the text sections form that cx record print
// writes, one line per entry. It is for people to read. Only the binary
// form is read back.
func RecordText(record *Record) []byte {
	header := &record.RecordHeader
	run := textsections.TextSection{TextSectionName: "record", TextSectionColumns: []textsections.TextSectionColumnName{"key", "value"}}
	run.TextSectionEntries = recordTextLines(
		fmt.Sprintf("format %d", RecordFormatVersion),
		fmt.Sprintf("program-hash %x", header.RecordHeaderProgramHash),
		fmt.Sprintf("policy-hash %x", header.RecordHeaderPolicyHash),
		fmt.Sprintf("profile %q", header.RecordHeaderProfile),
		"providers "+recordTextQuoted(header.RecordHeaderProviderNames),
		fmt.Sprintf("random-seed %x", header.RecordHeaderRandomSeed),
		fmt.Sprintf("header-hash %x", record.RecordHeaderHash),
	)
	entries := textsections.TextSection{TextSectionName: "entries", TextSectionColumns: []textsections.TextSectionColumnName{"sequence", "steps", "class", "command", "result", "chain-hash"}}
	for index := range record.RecordEntries {
		entry := &record.RecordEntries[index]
		command := &entry.RecordEntryCommand
		line := fmt.Sprintf("%d %d %s %s resource=%d integers=%s bytes=%s", entry.RecordEntrySequence, entry.RecordEntryStepCount, hostcommand.CommandClassName(entry.RecordEntryClass), hostcommand.CommandKindName(command.CommandKind), command.CommandResource, recordTextIntegers(&command.CommandIntegers), fmt.Sprintf("%q", command.CommandBytes))
		if hostcommand.CommandClassRecorded(entry.RecordEntryClass) {
			entryResult := &entry.RecordEntryResult
			line += fmt.Sprintf(" -> code=%d resource=%d integers=%s bytes=%s", entryResult.CommandResultCode, entryResult.CommandResultResource, recordTextIntegers(&entryResult.CommandResultIntegers), fmt.Sprintf("%q", entryResult.CommandResultBytes))
		} else {
			line += fmt.Sprintf(" -> result-hash=%x", entry.RecordEntryResultHash)
		}
		line += fmt.Sprintf(" chain-hash=%x", entry.RecordEntryChainHash)
		entries.TextSectionEntries = append(entries.TextSectionEntries, textsections.TextSectionEntry{TextSectionEntryText: textsections.TextSectionEntryLineText(line)})
	}
	signature := "signature none"
	if record.RecordSigned {
		signature = "signature " + record.RecordSignature.Hex()
	}
	end := textsections.TextSection{TextSectionName: "end", TextSectionColumns: []textsections.TextSectionColumnName{"key", "value"}}
	end.TextSectionEntries = recordTextLines(
		fmt.Sprintf("entries %d", len(record.RecordEntries)),
		fmt.Sprintf("head %x", RecordHead(record)),
		signature,
	)
	return textsections.TextSectionsWrite([]textsections.TextSectionCommentText{"CX host command record, see docs/Sandbox.md"}, []textsections.TextSection{run, entries, end})
}

// recordTextLines returns one section entry per line.
func recordTextLines(lines ...string) []textsections.TextSectionEntry {
	entries := make([]textsections.TextSectionEntry, len(lines))
	for index, line := range lines {
		entries[index].TextSectionEntryText = textsections.TextSectionEntryLineText(line)
	}
	return entries
}

// recordTextIntegers returns integers joined by commas.
func recordTextIntegers(integers *[hostcommand.CommandIntegerCount]int64) string {
	texts := make([]string, len(integers))
	for index, integer := range integers {
		texts[index] = strconv.FormatInt(integer, 10)
	}
	return strings.Join(texts, ",")
}

// recordTextQuoted returns providerNames quoted and joined by spaces.
func recordTextQuoted(providerNames []RecordProviderName) string {
	texts := make([]string, len(providerNames))
	for index, providerName := range providerNames {
		texts[index] = fmt.Sprintf("%q", providerName)
	}
	return strings.Join(texts, " ")
}
