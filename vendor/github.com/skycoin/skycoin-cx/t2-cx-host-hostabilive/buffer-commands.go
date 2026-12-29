package hostabilive

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

func (host *LiveHost) bufferCreate(command hostabi.Command, bufferMemory []byte) {
	gid, address, commandError := host.liveHostBuffers.BufferTableCreate(command.CommandField(hostabi.BufferCreateByteCountOffset), bufferMemory)
	command.CommandFieldSet(hostabi.BufferCreateBufferGidOffset, gid)
	command.CommandFieldSet(hostabi.BufferCreateBufferAddressOffset, address)
	command.CommandErrorSet(commandError)
}

func (host *LiveHost) bufferReferenceAdd(command hostabi.Command) {
	command.CommandErrorSet(host.liveHostBuffers.BufferTableReferenceAdd(command.CommandField(hostabi.BufferReferenceAddBufferGidOffset)))
}

func (host *LiveHost) bufferReferenceRemove(command hostabi.Command) {
	command.CommandErrorSet(host.liveHostBuffers.BufferTableReferenceRemove(command.CommandField(hostabi.BufferReferenceRemoveBufferGidOffset)))
}

func (host *LiveHost) bufferBytesWrite(command hostabi.Command, bufferMemory []byte) {
	count := command.CommandField(hostabi.BufferBytesWriteByteCountOffset)
	content, inside := commandBytes(command, hostabi.BufferBytesWriteBytesOffset, count)
	if !inside {
		command.CommandErrorSet(hostabi.CommandErrorRange)
		return
	}
	target, commandError := host.liveHostBuffers.BufferTableRange(command.CommandField(hostabi.BufferBytesWriteBufferGidOffset), command.CommandField(hostabi.BufferBytesWriteBufferPositionOffset), count, bufferMemory)
	copy(target, content)
	command.CommandErrorSet(commandError)
}

func (host *LiveHost) bufferBytesRead(command hostabi.Command, bufferMemory []byte) {
	count := command.CommandField(hostabi.BufferBytesReadByteCountOffset)
	content, inside := commandBytes(command, hostabi.BufferBytesReadBytesOffset, count)
	if !inside {
		command.CommandErrorSet(hostabi.CommandErrorRange)
		return
	}
	source, commandError := host.liveHostBuffers.BufferTableRange(command.CommandField(hostabi.BufferBytesReadBufferGidOffset), command.CommandField(hostabi.BufferBytesReadBufferPositionOffset), count, bufferMemory)
	copy(content, source)
	command.CommandErrorSet(commandError)
}
