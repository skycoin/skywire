package hostabirecord

import (
	"bytes"
	"encoding/binary"
	"fmt"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// ReplayHost answers a run from the record of an earlier one. It opens no file.
// A command that differs from the record ends the program.
type ReplayHost struct {
	replayHostInner        hostabi.CommandHost
	replayHostEntries      []byte
	replayHostAddresses    bufferAddresses
	replayHostCommandCount int64
	replayHostError        error
}

// ReplayHostMake returns a host that answers from record. inner runs the
// commands that reach nothing outside the program, to compare them.
func ReplayHostMake(inner hostabi.CommandHost, record []byte) (*ReplayHost, error) {
	entries, found := bytes.CutPrefix(record, []byte(recordHeader))
	if !found {
		return nil, replayError("it is not a host ABI record of this version")
	}
	if err := recordEntriesCheck(entries); err != nil {
		return nil, err
	}
	return &ReplayHost{replayHostInner: inner, replayHostEntries: entries}, nil
}

// CommandHostRun answers command, false when it differs from the record.
func (host *ReplayHost) CommandHostRun(command hostabi.Command, bufferMemory []byte) bool {
	if host.replayHostError == nil {
		host.replayHostError = host.replayHostCommandAnswer(command, bufferMemory)
	}
	return host.replayHostError == nil
}

func (host *ReplayHost) replayHostCommandAnswer(command hostabi.Command, bufferMemory []byte) error {
	host.replayHostCommandCount++
	commandType := command.CommandTypeOf()
	entry := host.replayHostEntries
	recordedType := hostabi.CommandType(binary.LittleEndian.Uint16(entry))
	if recordedType != commandType {
		return replayError(fmt.Sprintf("command %d is %s, the record has %s", host.replayHostCommandCount, commandNameOf(commandType), commandNameOf(recordedType)))
	}
	if host.replayHostAddresses.inputChecksum(command, bufferMemory) != binary.LittleEndian.Uint32(entry[2:]) {
		return replayError(fmt.Sprintf("command %d, %s, has other inputs than the record", host.replayHostCommandCount, commandNameOf(commandType)))
	}
	outputs := commandOutputs(command)
	recordedOutputs := entry[recordEntryHeaderSizeBytes : recordEntryHeaderSizeBytes+len(outputs)]
	recordedError := hostabi.CommandError(binary.LittleEndian.Uint64(entry[10:]))
	host.replayHostEntries = entry[recordEntryHeaderSizeBytes+len(outputs):]
	if commandComputed(commandType) {
		if !host.replayHostInner.CommandHostRun(command, bufferMemory) {
			return replayError(fmt.Sprintf("command %d, %s, did not run", host.replayHostCommandCount, commandNameOf(commandType)))
		}
		if command.CommandErrorOf() != recordedError || !bytes.Equal(outputs, recordedOutputs) || outputChecksum(command) != binary.LittleEndian.Uint32(entry[6:]) {
			return replayError(fmt.Sprintf("command %d, %s, gives another result than the record", host.replayHostCommandCount, commandNameOf(commandType)))
		}
		host.replayHostAddresses.bufferAddressLearn(command)
		return nil
	}
	copy(outputs, recordedOutputs)
	command.CommandErrorSet(recordedError)
	if commandType == hostabi.CommandTypeFileBytesRead {
		byteCount := command.CommandField(hostabi.FileBytesReadByteCountReadOffset)
		copy(host.replayHostAddresses.fileBytes(command, byteCount, bufferMemory), host.replayHostEntries[:byteCount])
		host.replayHostEntries = host.replayHostEntries[byteCount:]
	}
	return nil
}

// ReplayHostEnd returns how the run differed from the record, nil when it made
// every command of it.
func (host *ReplayHost) ReplayHostEnd() error {
	if host.replayHostError == nil && binary.LittleEndian.Uint16(host.replayHostEntries) != recordEntryEnd {
		return replayError(fmt.Sprintf("the program ended after %d commands, before the record", host.replayHostCommandCount))
	}
	return host.replayHostError
}

// commandNameOf returns the name of commandType for a message.
func commandNameOf(commandType hostabi.CommandType) hostabi.CommandName {
	if commandType == recordEntryEnd {
		return "its end"
	}
	return hostabi.CommandDefinitionOf(commandType).CommandDefinitionName
}
