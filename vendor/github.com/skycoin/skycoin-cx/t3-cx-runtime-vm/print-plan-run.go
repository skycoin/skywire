package vm

import (
	"encoding/binary"
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// The print plans of printf %v, see ir.PrintPlanKind. A plan prints what
// PrintableValueAppend in t3-cx-core-ast/printable-value-append.go prints for the same
// type, with the same checks against the end of memory.

// The texts of a plan, as bytes so the run path has no Go string (requirement
// 13). printPlanTextInvalid is printValueInvalid of the old loop. Read only.
var (
	printPlanTextInvalid = []byte("<invalid address>")
	printPlanTextNil     = []byte("<nil>")
	printPlanTextComma   = []byte(", ")
	printPlanTextColon   = []byte(": ")
)

// printPlanDepthMax bounds the nesting of a plan the machine follows, which
// pointers between structs make as deep as the data.
const printPlanDepthMax = 1 << 16

// printPlanValueMax is the most bytes one value of a plan prints, a float64 in
// the %v form, 24 bytes, or a pointer in hexadecimal.
const printPlanValueMax = 32

// printPlanSink takes the text of a plan. Printed to the output, the first
// printPlanSinkSkip bytes went out before an earlier StopOutputFull and the
// text stops when the output is full. Formatted, it goes to the format
// buffer of sprintf.
type printPlanSink struct {
	printPlanSinkMachine   *Machine
	printPlanSinkFormatted bool
	printPlanSinkSkip      uint64
	printPlanSinkWritten   uint64
	printPlanSinkFull      bool
}

func (sink *printPlanSink) write(text []byte) {
	machine := sink.printPlanSinkMachine
	if sink.printPlanSinkFormatted {
		machine.formatAppend(text)
		return
	}
	if sink.printPlanSinkFull {
		return
	}
	start := uint64(0)
	if sink.printPlanSinkWritten < sink.printPlanSinkSkip {
		start = min(sink.printPlanSinkSkip-sink.printPlanSinkWritten, uint64(len(text)))
	}
	out := machine.MachineOutput
	n := min(uint64(len(text))-start, uint64(cap(out)-len(out)))
	machine.MachineOutput = append(out, text[start:start+n]...)
	sink.printPlanSinkWritten += start + n
	if start+n < uint64(len(text)) {
		sink.printPlanSinkFull = true
	}
}

func (sink *printPlanSink) writeByte(text byte) {
	sink.write(append(sink.printPlanSinkMachine.machinePrintPlanScratch[:0], text))
}

// printPlanRun runs OpcodePrintPlan and OpcodeFormatPlan.
func (machine *Machine) printPlanRun(in *ir.Instr, a uint32) Stop {
	text := machine.MachineImage.ImageText[in.InstrN : in.InstrN+in.InstrM]
	if len(text) < 5 {
		return stopSlow
	}
	address := uint64(a)
	if text[0] == 1 {
		address = uint64(rUI32(machine.MachineMemory, a)) + uint64(binary.LittleEndian.Uint32(text[1:]))
	}
	sink := printPlanSink{
		printPlanSinkMachine:   machine,
		printPlanSinkFormatted: in.InstrOpcode == ir.OpcodeFormatPlan,
		printPlanSinkSkip:      uint64(machine.machinePrintCursor),
	}
	machine.printPlanNode(&sink, text[5:], 0, address, 0)
	if sink.printPlanSinkFull {
		machine.machinePrintCursor = uint32(sink.printPlanSinkWritten)
		machine.machineResumePc = machine.MachinePc
		return StopOutputFull
	}
	machine.machinePrintCursor = 0
	return stopSlow
}

// printPlanFits is printMemoryFits of the old loop.
func (machine *Machine) printPlanFits(address uint64, sizeBytes uint64) bool {
	end := uint64(machine.machineHeapEnd)
	return address <= end && sizeBytes <= end-address
}

// printPlanNode prints the node at at of plan for the value at address.
func (machine *Machine) printPlanNode(sink *printPlanSink, plan []byte, at uint32, address uint64, depth int) {
	if depth > printPlanDepthMax || uint64(at)+5 > uint64(len(plan)) {
		return
	}
	end := binary.LittleEndian.Uint32(plan[at+1:])
	if end <= at || uint64(end) > uint64(len(plan)) {
		return
	}
	node := plan[at+5 : end]
	word := func(i uint32) uint32 {
		if uint64(i)+4 > uint64(len(node)) {
			return 0
		}
		return binary.LittleEndian.Uint32(node[i:])
	}
	mem := machine.MachineMemory
	switch ir.PrintPlanKind(plan[at]) {
	case ir.PrintPlanKindAtomic:
		if len(node) < 1 {
			return
		}
		machine.printPlanAtomic(sink, valuetypes.Code(node[0]), address)
	case ir.PrintPlanKindPointer:
		if !machine.printPlanFits(address, uint64(valuetypes.PointerSizeBytes)) {
			sink.write(printPlanTextInvalid)
			return
		}
		machine.printPlanPointer(sink, rPointer(mem, uint32(address)))
	case ir.PrintPlanKindAddress:
		sink.write(strconv.AppendUint(append(sink.printPlanSinkMachine.machinePrintPlanScratch[:0], '0', 'x'), address, 16))
	case ir.PrintPlanKindAmpersand:
		sink.writeByte('&')
		machine.printPlanNode(sink, plan, at+5, address, depth+1)
	case ir.PrintPlanKindArray:
		machine.printPlanElements(sink, plan, at+5+9, address, uint64(word(0)), uint64(word(4)), len(node) > 8 && node[8] == 1, depth)
	case ir.PrintPlanKindSlice:
		if !machine.printPlanFits(address, uint64(valuetypes.PointerSizeBytes)) {
			sink.write(printPlanTextInvalid)
			return
		}
		heapObjectAddress := rPointer(mem, uint32(address))
		const headers = uint64(valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes)
		count := uint64(0)
		if heapObjectAddress != 0 {
			if !machine.printPlanFits(heapObjectAddress, headers) {
				sink.write(printPlanTextInvalid)
				return
			}
			count = rPointer(mem, uint32(heapObjectAddress)+uint32(valuetypes.ObjectHeaderSizeBytes+valuetypes.PointerSizeBytes))
		}
		machine.printPlanElements(sink, plan, at+5+5, heapObjectAddress+headers, count, uint64(word(0)), len(node) > 4 && node[4] == 1, depth)
	case ir.PrintPlanKindStruct:
		machine.printPlanStruct(sink, plan, at, address, depth)
	case ir.PrintPlanKindStructPointer:
		if !machine.printPlanFits(address, uint64(valuetypes.PointerSizeBytes)) {
			sink.write(printPlanTextInvalid)
			return
		}
		pointer := rPointer(mem, uint32(address))
		if pointer == 0 {
			machine.printPlanPointer(sink, 0)
			return
		}
		if pointer >= uint64(machine.machineDataEnd) {
			pointer += uint64(valuetypes.ObjectHeaderSizeBytes)
		}
		if !machine.printPlanFits(pointer, uint64(word(0))) {
			sink.write(printPlanTextInvalid)
			return
		}
		sink.writeByte('&')
		machine.printPlanNode(sink, plan, at+5+4, pointer, depth+1)
	case ir.PrintPlanKindReference:
		machine.printPlanNode(sink, plan, word(0), address, depth+1)
	}
}

// printPlanElements is the loop of appendValueAt over count elements of the
// child node at child, stride bytes apart from address.
func (machine *Machine) printPlanElements(sink *printPlanSink, plan []byte, child uint32, address uint64, count uint64, stride uint64, spaced bool, depth int) {
	end := uint64(machine.machineHeapEnd)
	if count > 0 && stride > 0 && (!machine.printPlanFits(address, 0) || count > (end-address)/stride) {
		sink.write(printPlanTextInvalid)
		return
	}
	sink.writeByte('[')
	for c := uint64(0); c < count; c++ {
		if c > 0 {
			if spaced {
				sink.writeByte(' ')
			} else {
				sink.write(printPlanTextComma)
			}
		}
		machine.printPlanNode(sink, plan, child, address+c*stride, depth+1)
		if sink.printPlanSinkFull {
			return
		}
	}
	sink.writeByte(']')
}

// printPlanStruct is appendStructAt for the struct node at at.
func (machine *Machine) printPlanStruct(sink *printPlanSink, plan []byte, at uint32, address uint64, depth int) {
	end := binary.LittleEndian.Uint32(plan[at+1:])
	position := at + 5
	if uint64(position)+4 > uint64(end) {
		return
	}
	count := binary.LittleEndian.Uint32(plan[position:])
	position += 4
	sink.writeByte('{')
	for c := uint32(0); c < count; c++ {
		if uint64(position)+4 > uint64(end) {
			return
		}
		nameSizeBytes := binary.LittleEndian.Uint32(plan[position:])
		position += 4
		if uint64(position)+uint64(nameSizeBytes)+4+5 > uint64(end) {
			return
		}
		if c > 0 {
			sink.write(printPlanTextComma)
		}
		sink.write(plan[position : position+nameSizeBytes])
		sink.write(printPlanTextColon)
		position += nameSizeBytes
		offset := binary.LittleEndian.Uint32(plan[position:])
		position += 4
		machine.printPlanNode(sink, plan, position, address+uint64(offset), depth+1)
		if sink.printPlanSinkFull {
			return
		}
		next := binary.LittleEndian.Uint32(plan[position+1:])
		if next <= position {
			return
		}
		position = next
	}
	sink.writeByte('}')
}

// printPlanPointer is appendPointer of the old loop.
func (machine *Machine) printPlanPointer(sink *printPlanSink, pointer uint64) {
	if pointer == 0 {
		sink.write(printPlanTextNil)
		return
	}
	sink.write(strconv.AppendUint(append(sink.printPlanSinkMachine.machinePrintPlanScratch[:0], '0', 'x'), pointer, 16))
}

// printPlanAtomic is appendAtomic of the old loop.
func (machine *Machine) printPlanAtomic(sink *printPlanSink, typ valuetypes.Code, address uint64) {
	switch typ {
	case valuetypes.BOOL, valuetypes.STR, valuetypes.I8, valuetypes.I16, valuetypes.I32, valuetypes.I64, valuetypes.UI8, valuetypes.UI16, valuetypes.UI32, valuetypes.UI64, valuetypes.F32, valuetypes.F64:
		if !machine.printPlanFits(address, uint64(typ.Size())) {
			sink.write(printPlanTextInvalid)
			return
		}
	default:
		return
	}
	mem := machine.MachineMemory
	if typ != valuetypes.STR {
		sink.write(printValue(sink.printPlanSinkMachine.machinePrintPlanScratch[:0], mem, uint32(address), typ, 'v'))
		return
	}
	heapObjectAddress := rPointer(mem, uint32(address))
	if heapObjectAddress == 0 {
		return
	}
	if !machine.printPlanFits(heapObjectAddress, uint64(valuetypes.ObjectHeaderSizeBytes)) {
		sink.write(printPlanTextInvalid)
		return
	}
	objectSizeBytes := uint64(valuetypes.ObjectSizeRead(mem, valuetypes.Pointer(heapObjectAddress)))
	if objectSizeBytes < uint64(valuetypes.ObjectHeaderSizeBytes) || !machine.printPlanFits(heapObjectAddress, objectSizeBytes) {
		sink.write(printPlanTextInvalid)
		return
	}
	sink.write(mem[heapObjectAddress+uint64(valuetypes.ObjectHeaderSizeBytes) : heapObjectAddress+objectSizeBytes])
}
