package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// cxirBlock reads the inputs of a cxir opcode from its block in order and
// writes its output after them.
type cxirBlock struct {
	memory []byte
	at     uint32
}

func (block *cxirBlock) i64() int64 {
	operand := valuetypes.I64Read(block.memory, valuetypes.Pointer(block.at))
	block.at += 8
	return operand
}

func (block *cxirBlock) i32() int32 {
	operand := valuetypes.I32Read(block.memory, valuetypes.Pointer(block.at))
	block.at += 4
	return operand
}

// bytes returns the value or buffer whose address and size the lowering
// wrote, empty when it lies outside memory.
func (block *cxirBlock) bytes() []byte {
	operand := reflectBlockBytes(block.memory, block.at)
	block.at += 2 * machinePointerSizeBytes
	return operand
}

func (block *cxirBlock) i64Write(operand int64) {
	valuetypes.I64Write(block.memory, valuetypes.Pointer(block.at), operand)
}

func (block *cxirBlock) i32Write(operand int32) {
	valuetypes.I32Write(block.memory, valuetypes.Pointer(block.at), operand)
}
