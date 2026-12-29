//go:build !cxcore || cxcorelibrarynet

// VIOLATION HOST-097: N, the executor calls the sockets of the host itself.
// cx-host-abi.tcp-socket_bytes-receive replaces it.

package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-networkbatch"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// The opcodes of the net library on vm, decision D119. A core built
// without cxcorelibrarynet leaves this file out, so it links no socket code,
// see net-opcode-run_nocxcorelibrarynet.go.

// netBlock reads the inputs and writes the outputs of a net opcode in
// order, as the lowering packs them in the block at sp.
type netBlock struct {
	blockMemory []byte
	blockOffset uint32
}

func (block *netBlock) blockI32() int32 {
	operand := valuetypes.I32Read(block.blockMemory, valuetypes.Pointer(block.blockOffset))
	block.blockOffset += 4
	return operand
}

func (block *netBlock) blockI32Write(operand int32) {
	valuetypes.I32Write(block.blockMemory, valuetypes.Pointer(block.blockOffset), operand)
	block.blockOffset += 4
}

func (block *netBlock) blockBoolWrite(operand bool) {
	valuetypes.BoolWrite(block.blockMemory, valuetypes.Pointer(block.blockOffset), operand)
	block.blockOffset++
}

func (block *netBlock) blockBool() bool {
	operand := valuetypes.BoolRead(block.blockMemory, valuetypes.Pointer(block.blockOffset))
	block.blockOffset++
	return operand
}

// blockBuffer returns the ui8 array at the address and size the lowering
// wrote, empty when it lies outside memory.
func (block *netBlock) blockBuffer() []byte {
	address := uint64(valuetypes.PtrRead(block.blockMemory, valuetypes.Pointer(block.blockOffset)))
	bufferSizeBytes := uint64(valuetypes.PtrRead(block.blockMemory, valuetypes.Pointer(block.blockOffset+machinePointerSizeBytes)))
	block.blockOffset += 2 * machinePointerSizeBytes
	if address+bufferSizeBytes > uint64(len(block.blockMemory)) {
		return nil
	}
	return block.blockMemory[address : address+bufferSizeBytes]
}

// blockAddress returns the host of a str input and the i32 port after it,
// joined as Go's net package takes them, in new bytes.
func (block *netBlock) blockAddress() []byte {
	text, _ := memoryStrRead(block.blockMemory, block.blockOffset, uint32(len(block.blockMemory)))
	block.blockOffset += machinePointerSizeBytes
	return networkbatch.NetAddressAppend(nil, text, block.blockI32())
}

// netBufferLength clamps bufferUsedBytes, the length the program passes, to
// the buffer.
func netBufferLength(buffer []byte, bufferUsedBytes int32) []byte {
	return buffer[:max(0, min(int(bufferUsedBytes), len(buffer)))]
}

// netOpcodeRun runs the net opcode op of netState on the block at offset. It reports
// false for an update the net replay record does not hold.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func netOpcodeRun(netState *MachineNetState, op ir.Opcode, memory []byte, offset uint32) bool {
	block := netBlock{memory, offset}
	switch op {
	case ir.OpcodeNetUpdate:
		count := netState.NetUpdate(block.blockI32())
		if count < 0 {
			return false
		}
		block.blockI32Write(count)
	case ir.OpcodeNetReadyCount:
		block.blockI32Write(netState.NetReadyCount())
	case ir.OpcodeNetReadyNext:
		socketIndex, trigger, entryIndex, detail := netState.NetReadyNext()
		block.blockI32Write(socketIndex)
		block.blockI32Write(int32(trigger))
		block.blockI32Write(entryIndex)
		block.blockI32Write(detail)
	case ir.OpcodeNetClock:
		valuetypes.I64Write(memory, valuetypes.Pointer(offset), netState.NetClock())
	case ir.OpcodeNetRead:
		socketIndex, entryIndex, buffer, payloadOffset := block.blockI32(), block.blockI32(), block.blockBuffer(), block.blockI32()
		block.blockI32Write(netState.NetRead(socketIndex, entryIndex, buffer, payloadOffset))
	case ir.OpcodeNetWrite:
		socketIndex, buffer := block.blockI32(), block.blockBuffer()
		buffer = netBufferLength(buffer, block.blockI32())
		block.blockI32Write(netState.NetWrite(socketIndex, buffer))
	case ir.OpcodeNetClose:
		block.blockBoolWrite(netState.NetClose(block.blockI32()))
	case ir.OpcodeNetTimeoutSet:
		socketIndex, milliseconds := block.blockI32(), block.blockI32()
		block.blockBoolWrite(netState.NetTimeoutSet(socketIndex, milliseconds))
	case ir.OpcodeNetWriteWaitSet:
		socketIndex, wait := block.blockI32(), block.blockBool()
		block.blockBoolWrite(netState.NetWriteWaitSet(socketIndex, wait))
	case ir.OpcodeNetReadPauseSet:
		socketIndex, paused := block.blockI32(), block.blockBool()
		block.blockBoolWrite(netState.NetReadPauseSet(socketIndex, paused))
	case ir.OpcodeNetTCPListen:
		block.blockI32Write(netState.NetTCPListen(block.blockAddress()))
	case ir.OpcodeNetTCPDial:
		block.blockI32Write(netState.NetTCPDial(block.blockAddress()))
	case ir.OpcodeNetUDPListen:
		block.blockI32Write(netState.NetUDPListen(block.blockAddress()))
	case ir.OpcodeNetUDPDial:
		block.blockI32Write(netState.NetUDPDial(block.blockAddress()))
	case ir.OpcodeNetUDPReadFrom:
		socketIndex, entryIndex, buffer, payloadOffset := block.blockI32(), block.blockI32(), block.blockBuffer(), block.blockI32()
		readSizeBytes, peer := netState.NetUDPReadFrom(socketIndex, entryIndex, buffer, payloadOffset)
		block.blockI32Write(readSizeBytes)
		block.blockI32Write(peer)
	case ir.OpcodeNetUDPWriteTo:
		socketIndex, peer, buffer := block.blockI32(), block.blockI32(), block.blockBuffer()
		buffer = netBufferLength(buffer, block.blockI32())
		block.blockI32Write(netState.NetUDPWriteTo(socketIndex, peer, buffer))
	case ir.OpcodeNetUDPPeerResolve:
		block.blockI32Write(netState.NetUDPPeerResolve(block.blockAddress()))
	}
	return true
}
