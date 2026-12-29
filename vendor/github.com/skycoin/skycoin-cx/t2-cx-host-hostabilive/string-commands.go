package hostabilive

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

func (host *LiveHost) stringCreate(command hostabi.Command) {
	text, inside := commandBytes(command, hostabi.StringCreateBytesOffset, command.CommandField(hostabi.StringCreateByteCountOffset))
	if !inside {
		command.CommandErrorSet(hostabi.CommandErrorRange)
		return
	}
	gid, commandError := host.liveHostStrings.StringTableCreate(text)
	command.CommandFieldSet(hostabi.StringCreateStringGidOffset, gid)
	command.CommandErrorSet(commandError)
}

func (host *LiveHost) stringReferenceRemove(command hostabi.Command) {
	command.CommandErrorSet(host.liveHostStrings.StringTableReferenceRemove(command.CommandField(hostabi.StringReferenceRemoveStringGidOffset)))
}

// commandBytes returns count bytes of command from offset on, false when the
// struct does not hold them.
func commandBytes(command hostabi.Command, offset int, count int64) ([]byte, bool) {
	if count < 0 || count > int64(len(command)-offset) {
		return nil, false
	}
	return command[offset : offset+int(count)], true
}
