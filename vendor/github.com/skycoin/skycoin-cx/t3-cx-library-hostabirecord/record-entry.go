// Package hostabirecord records the commands of the CX host ABI of one run and
// replays them, docs/CxHostAbi.md. Both are a hostabi.CommandHost around another.
package hostabirecord

import (
	"encoding/binary"
	"hash/crc32"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// recordHeader starts a record. Its number changes with the layout.
const recordHeader = "cx-host-abi record 1\n"

// An entry is the command type as u16, the checksum of the inputs and of the
// output bytes as u32, the error and the outputs as i64, all little endian. The
// bytes file_bytes-read put into a buffer follow. The last entry is
// recordEntryEnd and the count of commands as i64.
const (
	recordEntryEnd             = 0
	recordEntryTypeSizeBytes   = 2
	recordEntryHeaderSizeBytes = recordEntryTypeSizeBytes + 4 + 4 + 8
	recordFieldSizeBytes       = 8
)

// recordChecksumTable is the polynomial that processors compute. Read only.
var recordChecksumTable = crc32.MakeTable(crc32.Castagnoli)

// bufferAddresses holds the address of each buffer, learned from
// buffer_create, so that the bytes a file command moves can be found.
type bufferAddresses [hostabi.BufferTableCountMaximum]int64

// bufferAddressLearn keeps the address a buffer_create gave.
func (addresses *bufferAddresses) bufferAddressLearn(command hostabi.Command) {
	if command.CommandTypeOf() == hostabi.CommandTypeBufferCreate && command.CommandErrorOf() == hostabi.CommandErrorNone {
		addresses[uint32(command.CommandField(hostabi.BufferCreateBufferGidOffset))%hostabi.BufferTableCountMaximum] = command.CommandField(hostabi.BufferCreateBufferAddressOffset)
	}
}

// fileBytes returns byteCount bytes of the buffer a file_bytes-read or
// file_bytes-write names, which have one layout, nil when they lie outside.
func (addresses *bufferAddresses) fileBytes(command hostabi.Command, byteCount int64, bufferMemory []byte) []byte {
	index := uint32(command.CommandField(hostabi.FileBytesReadBufferGidOffset))
	position := command.CommandField(hostabi.FileBytesReadBufferPositionOffset)
	memoryBytes := int64(len(bufferMemory))
	if index >= hostabi.BufferTableCountMaximum || position < 0 || position > memoryBytes || byteCount < 0 || byteCount > memoryBytes {
		return nil
	}
	start := addresses[index] + position
	if start+byteCount > memoryBytes {
		return nil
	}
	return bufferMemory[start : start+byteCount]
}

// inputChecksum covers the type, the input fields and the input bytes, those of
// the buffer for file_bytes-write.
func (addresses *bufferAddresses) inputChecksum(command hostabi.Command, bufferMemory []byte) uint32 {
	commandType := command.CommandTypeOf()
	fieldsEnd := commandInputsEnd(commandType)
	checksum := crc32.Update(uint32(commandType), recordChecksumTable, command[hostabi.CommandHeaderSizeBytes:fieldsEnd])
	switch commandType {
	case hostabi.CommandTypeStringCreate, hostabi.CommandTypeBufferBytesWrite:
		checksum = crc32.Update(checksum, recordChecksumTable, command[hostabi.CommandSizeTable[commandType.CommandTypeIndex()]:])
	case hostabi.CommandTypeFileBytesWrite:
		checksum = crc32.Update(checksum, recordChecksumTable, addresses.fileBytes(command, command.CommandField(hostabi.FileBytesWriteByteCountOffset), bufferMemory))
	}
	return checksum
}

// outputChecksum covers the bytes buffer_bytes-read gives, 0 for a command
// without output bytes.
func outputChecksum(command hostabi.Command) uint32 {
	if command.CommandTypeOf() != hostabi.CommandTypeBufferBytesRead {
		return 0
	}
	return crc32.Checksum(command[hostabi.BufferBytesReadBytesOffset:], recordChecksumTable)
}

func commandInputsEnd(commandType hostabi.CommandType) int {
	return hostabi.CommandHeaderSizeBytes + hostabi.CommandFieldSizeBytes*hostabi.CommandInputCountTable[commandType.CommandTypeIndex()]
}

// commandOutputs returns the output fields of command.
func commandOutputs(command hostabi.Command) []byte {
	commandType := command.CommandTypeOf()
	return command[commandInputsEnd(commandType):hostabi.CommandSizeTable[commandType.CommandTypeIndex()]]
}

// commandComputed reports a command whose outputs follow from the run alone, so
// a replay computes them. The outputs of every other command come from outside.
func commandComputed(commandType hostabi.CommandType) bool {
	switch commandType {
	case hostabi.CommandTypeTestSumProduct, hostabi.CommandTypeStringCreate, hostabi.CommandTypeStringReferenceRemove,
		hostabi.CommandTypeBufferCreate, hostabi.CommandTypeBufferReferenceAdd, hostabi.CommandTypeBufferReferenceRemove,
		hostabi.CommandTypeBufferBytesWrite, hostabi.CommandTypeBufferBytesRead:
		return true
	}
	return false
}

// recordEntryAppend appends the entry of command, which ran, to buffer.
func recordEntryAppend(buffer []byte, command hostabi.Command, inputs uint32) []byte {
	buffer = binary.LittleEndian.AppendUint16(buffer, uint16(command.CommandTypeOf()))
	buffer = binary.LittleEndian.AppendUint32(buffer, inputs)
	buffer = binary.LittleEndian.AppendUint32(buffer, outputChecksum(command))
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(command.CommandErrorOf()))
	return append(buffer, commandOutputs(command)...)
}
