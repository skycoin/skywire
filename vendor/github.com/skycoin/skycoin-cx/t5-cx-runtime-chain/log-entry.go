package chain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/skycoin/skycoin/src/cipher"

	textsections "github.com/skycoin/skycoin-cx/t0-cx-core-textsections"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// LogEntry is one signed entry of a chain log, a step written down: its
// sequence number, the hash it starts from, the hash it ends with, the
// steps it took and the call. Sequence 0 is genesis, which has no call.
type LogEntry struct {
	LogEntrySequence     uint64
	LogEntryPreviousHash [sha256.Size]byte
	LogEntryStateHash    [sha256.Size]byte
	LogEntryStepCount    uint64
	LogEntryCall         CallLineText
	LogEntrySignature    cipher.Sig
}

// logEntryDomain starts the bytes an entry signs, so a signature over an
// entry is never valid for anything else.
const logEntryDomain = "cx chain log entry 2\n"

// logSection names the section of a log file that holds the entries.
const logSection textsections.TextSectionHeaderName = "entries"

// logFormatSection names the section of a log file that holds its format,
// logFormatKey and logFormatVersion. Format 1, before step counts, had no
// such section.
const (
	logFormatSection textsections.TextSectionHeaderName = "log"
	logFormatKey     sectionKeyName                     = "format"
	logFormatVersion                                    = 2
)

// LogEntryHash returns the hash an entry is signed over: the sha256 of the
// domain, the sequence number, both state hashes, the step count and the
// call text.
func LogEntryHash(entry LogEntry) cipher.SHA256 {
	signedBytes := []byte(logEntryDomain)
	signedBytes = binary.BigEndian.AppendUint64(signedBytes, entry.LogEntrySequence)
	signedBytes = append(signedBytes, entry.LogEntryPreviousHash[:]...)
	signedBytes = append(signedBytes, entry.LogEntryStateHash[:]...)
	signedBytes = binary.BigEndian.AppendUint64(signedBytes, entry.LogEntryStepCount)
	signedBytes = append(signedBytes, entry.LogEntryCall...)
	return cipher.SumSHA256(signedBytes)
}

// LogEntrySign returns entry made from step and signed with secretKey.
func LogEntrySign(sequence uint64, call CallLineText, step Step, secretKey cipher.SecKey) (LogEntry, *Refusal) {
	entry := LogEntry{LogEntrySequence: sequence, LogEntryPreviousHash: step.StepPreviousHash, LogEntryStateHash: step.StepHash, LogEntryStepCount: step.StepStepCount, LogEntryCall: call}
	signature, err := cipher.SignHash(LogEntryHash(entry), secretKey)
	if err != nil {
		return entry, refusalNew(RefusalCodeEntry, "entry %d does not sign: %v", sequence, err)
	}
	entry.LogEntrySignature = signature
	return entry, nil
}

// LogEntryVerify returns nil when publicKey signed entry.
func LogEntryVerify(entry LogEntry, publicKey cipher.PubKey) *Refusal {
	if err := cipher.VerifyPubKeySignedHash(publicKey, entry.LogEntrySignature, LogEntryHash(entry)); err != nil {
		return refusalNew(RefusalCodeEntry, "the signature does not verify: %v", err)
	}
	return nil
}

// LogWrite returns entries in the CX text form, the format section and
// then one line per entry.
func LogWrite(entries []LogEntry) []byte {
	format := textsections.TextSection{TextSectionName: logFormatSection, TextSectionColumns: []textsections.TextSectionColumnName{"key", "value"}}
	format.TextSectionEntries = []textsections.TextSectionEntry{{TextSectionEntryText: textsections.TextSectionEntryLineText(fmt.Sprintf("%s %d", logFormatKey, logFormatVersion))}}
	section := textsections.TextSection{TextSectionName: logSection, TextSectionColumns: []textsections.TextSectionColumnName{"sequence", "previous-hash", "state-hash", "steps", "signature", "call"}}
	for _, entry := range entries {
		line := textsections.TextSectionEntryLineText(fmt.Sprintf("%d %x %x %d %s", entry.LogEntrySequence, entry.LogEntryPreviousHash, entry.LogEntryStateHash, entry.LogEntryStepCount, entry.LogEntrySignature.Hex()))
		if entry.LogEntryCall != "" {
			line += " " + textsections.TextSectionEntryLineText(entry.LogEntryCall)
		}
		section.TextSectionEntries = append(section.TextSectionEntries, textsections.TextSectionEntry{TextSectionEntryText: line})
	}
	return textsections.TextSectionsWrite([]textsections.TextSectionCommentText{"CX chain log, see docs/Chain.md"}, []textsections.TextSection{format, section})
}

// LogRead reads the entries LogWrite writes. It checks the format and the
// form of each line, not the signatures or the hashes, which LogReplay
// checks. A log of another format is refused.
func LogRead(content []byte) ([]LogEntry, *Refusal) {
	sections, err := textsections.TextSectionsRead(content)
	if err != nil {
		return nil, refusalNew(RefusalCodeEntry, "chain log: %v", err)
	}
	if problem := logFormatCheck(sections); problem != nil {
		return nil, problem
	}
	var entries []LogEntry
	for _, section := range sections[1:] {
		if section.TextSectionName != logSection {
			return nil, refusalNew(RefusalCodeEntry, "chain log: unknown section [%s]", section.TextSectionName)
		}
		for _, line := range section.TextSectionEntries {
			entry, problem := logEntryParse(line.TextSectionEntryText)
			if problem != nil {
				return nil, refusalNew(RefusalCodeEntry, "chain log line %d: %s", line.TextSectionEntryLine, problem.RefusalDescriptionText)
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// logFormatCheck returns nil when the first of sections is the format
// section of a log this cx reads.
func logFormatCheck(sections []textsections.TextSection) *Refusal {
	if len(sections) == 0 || sections[0].TextSectionName != logFormatSection {
		return refusalNew(RefusalCodeEntry, "chain log: no [%s] section, a log of format 1 written before steps were recorded, this cx reads format %d, publish the chain again", logFormatSection, logFormatVersion)
	}
	want := fmt.Sprintf("%s %d", logFormatKey, logFormatVersion)
	format := sections[0].TextSectionEntries
	if len(format) != 1 || strings.Join(strings.Fields(string(format[0].TextSectionEntryText)), " ") != want {
		return refusalNew(RefusalCodeEntry, "chain log: the [%s] section must hold only %q, this cx reads format %d", logFormatSection, want, logFormatVersion)
	}
	return nil
}

// logEntryParse reads one entry line of a log.
func logEntryParse(text textsections.TextSectionEntryLineText) (LogEntry, *Refusal) {
	var entry LogEntry
	fields := strings.SplitN(string(text), " ", 6)
	if len(fields) < 5 {
		return entry, refusalNew(RefusalCodeEntry, "want a sequence, two hashes, a step count, a signature and a call")
	}
	sequence, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return entry, refusalNew(RefusalCodeEntry, "%q is not a sequence number", fields[0])
	}
	entry.LogEntrySequence = sequence
	for index, hash := range []*[sha256.Size]byte{&entry.LogEntryPreviousHash, &entry.LogEntryStateHash} {
		decoded, err := hex.DecodeString(fields[1+index])
		if err != nil || len(decoded) != sha256.Size {
			return entry, refusalNew(RefusalCodeEntry, "%q is not a sha256 hash", fields[1+index])
		}
		copy(hash[:], decoded)
	}
	stepCount, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return entry, refusalNew(RefusalCodeEntry, "%q is not a step count", fields[3])
	}
	entry.LogEntryStepCount = stepCount
	signature, err := cipher.SigFromHex(fields[4])
	if err != nil {
		return entry, refusalNew(RefusalCodeEntry, "%q is not a signature", fields[4])
	}
	entry.LogEntrySignature = signature
	if len(fields) == 6 {
		entry.LogEntryCall = CallLineText(fields[5])
	}
	return entry, nil
}

// LogPublish runs genesis on the compiled prgrm and then calls, the work
// of the node that publishes a chain, and returns every step and its
// entry signed with secretKey.
func LogPublish(prgrm *ast.CXProgram, spec Spec, calls []Call, secretKey cipher.SecKey) ([]Step, []LogEntry, *Refusal) {
	step, problem := StepGenesis(prgrm, spec)
	if problem != nil {
		return nil, nil, problem
	}
	steps := []Step{step}
	entry, problem := LogEntrySign(0, "", step, secretKey)
	if problem != nil {
		return nil, nil, problem
	}
	entries := []LogEntry{entry}
	for index, call := range calls {
		step, problem = StepApply(step.StepState, spec, call)
		if problem != nil {
			return steps, entries, problem
		}
		entry, problem = LogEntrySign(uint64(index+1), CallText(call), step, secretKey)
		if problem != nil {
			return steps, entries, problem
		}
		steps = append(steps, step)
		entries = append(entries, entry)
	}
	return steps, entries, nil
}

// LogReplay checks entries from scratch, the work of every other node: it
// runs genesis on the compiled prgrm and then the call of each entry, and
// refuses the first entry that publicKey did not sign, that is out of
// order, or whose hashes or step count are not the ones the replay reaches. It returns
// the steps up to the refused entry.
func LogReplay(prgrm *ast.CXProgram, spec Spec, entries []LogEntry, publicKey cipher.PubKey) ([]Step, *Refusal) {
	var steps []Step
	var step Step
	for index, entry := range entries {
		if problem := LogEntryVerify(entry, publicKey); problem != nil {
			return steps, refusalNew(RefusalCodeEntry, "entry %d: %s", index, problem.RefusalDescriptionText)
		}
		if entry.LogEntrySequence != uint64(index) {
			return steps, refusalNew(RefusalCodeEntry, "entry %d has sequence %d", index, entry.LogEntrySequence)
		}
		var problem *Refusal
		if index == 0 {
			if entry.LogEntryCall != "" {
				return steps, refusalNew(RefusalCodeEntry, "entry 0 is genesis and has no call")
			}
			step, problem = StepGenesis(prgrm, spec)
		} else {
			if entry.LogEntryPreviousHash != step.StepHash {
				return steps, refusalNew(RefusalCodeEntry, "entry %d starts from %x, the replay is at %x", index, entry.LogEntryPreviousHash, step.StepHash)
			}
			var call Call
			call, problem = CallParse(entry.LogEntryCall)
			if problem == nil {
				step, problem = StepApply(step.StepState, spec, call)
			}
		}
		if problem != nil {
			return steps, refusalNew(RefusalCodeEntry, "entry %d: %s", index, problem.RefusalDescriptionText)
		}
		if entry.LogEntryPreviousHash != step.StepPreviousHash || entry.LogEntryStateHash != step.StepHash {
			return steps, refusalNew(RefusalCodeEntry, "entry %d says %x to %x, the replay gives %x to %x", index, entry.LogEntryPreviousHash, entry.LogEntryStateHash, step.StepPreviousHash, step.StepHash)
		}
		if entry.LogEntryStepCount != step.StepStepCount {
			return steps, refusalNew(RefusalCodeEntry, "entry %d says %d steps, the replay takes %d", index, entry.LogEntryStepCount, step.StepStepCount)
		}
		steps = append(steps, step)
	}
	return steps, nil
}
