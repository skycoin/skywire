package vm

import (
	"bytes"
	"math"
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// loop runs instructions from the saved state until a stop, stopHostAbi for an
// opcode hostAbiOpcodeRun runs, or stopSlow for one the slow path runs.
func (machine *Machine) loop() Stop {
	mem := machine.MachineMemory
	pc := machine.machineResumePc
	fp := machine.MachineFramePointer
	sp := machine.MachineStackPointer
	code := machine.MachineImage.ImageFuncs[machine.MachineFunction].FuncCode
	for {
		if operationCountEnabled {
			OperationCount++
		}
		in := &code[pc]
		pc++
		mode := uint32(in.InstrMode)
		a := in.InstrA + fp&-(mode&1)
		b := in.InstrB + fp&-(mode>>1&1)
		c := in.InstrC + fp&-(mode>>2&1)
		// Opcodes that store the same bits share a case, so loop stays small enough
		// for the Go inliner to inline the memory accessors, see check-vmloop.sh.
		switch in.InstrOpcode {
		case ir.OpcodeReturn:
			if machine.MachineDepth == 0 {
				return machine.stopAt(StopReturn, pc, fp, sp)
			}
			machine.MachineDepth--
			frame := &machine.MachineFrames[machine.MachineDepth]
			sp = fp
			pc, fp = frame.FramePc, frame.FramePointer
			machine.MachineFunction = frame.FrameFunction
			code = machine.MachineImage.ImageFuncs[frame.FrameFunction].FuncCode
		case ir.OpcodeJump, ir.OpcodeJumpIf:
			target := in.InstrM
			if in.InstrOpcode == ir.OpcodeJumpIf && mem[a] == 0 {
				target = in.InstrN
			}
			// Every loop jumps back, so a stop is seen within one pass of it.
			if target < pc && machine.MachineStopRequested.Load() {
				return machine.stopAt(StopProgramStopped, pc, fp, sp)
			}
			pc = target
		case ir.OpcodeZero:
			memoryZero(mem, a, in.InstrN)
		case ir.OpcodeMove:
			// A scalar copy written out, as a call here would spill the loop state.
			switch destination, source := c, a; in.InstrN {
			case 4:
				wUI32(mem, destination, rUI32(mem, source))
			case 8:
				wUI64(mem, destination, rUI64(mem, source))
			case 1:
				mem[destination] = mem[source]
			case 2:
				wUI16(mem, destination, rUI16(mem, source))
			default:
				return machine.stopAt(stopSlow, pc, fp, sp)
			}
		case ir.OpcodeCallFrame:
			n := in.InstrN
			if machine.MachineDepth+1 >= ir.ImageCallDepthMax || sp+n > machine.MachineImage.ImageStackSizeBytes {
				return machine.stopAt(StopStackOverflow, pc, fp, sp)
			}
			memoryZero(mem, sp, n)
		case ir.OpcodeCallArg:
			// A scalar copy written out, as a call here would spill the loop state.
			switch destination, source := sp+in.InstrC, a; in.InstrN {
			case 4:
				wUI32(mem, destination, rUI32(mem, source))
			case 8:
				wUI64(mem, destination, rUI64(mem, source))
			case 1:
				mem[destination] = mem[source]
			case 2:
				wUI16(mem, destination, rUI16(mem, source))
			default:
				return machine.stopAt(stopSlow, pc, fp, sp)
			}
		case ir.OpcodeCall:
			// The OpcodeCallFrame before it checked the depth and the stack.
			machine.MachineFrames[machine.MachineDepth] = Frame{FrameFunction: machine.MachineFunction, FramePc: pc, FramePointer: fp}
			machine.MachineDepth++
			machine.MachineFunction = in.InstrM
			callee := &machine.MachineImage.ImageFuncs[in.InstrM]
			fp = sp
			sp += callee.FuncFrameSizeBytes
			code = callee.FuncCode
			pc = 0
		case ir.OpcodeCallResult:
			// A scalar copy written out, as a call here would spill the loop state.
			switch destination, source := c, sp+in.InstrA; in.InstrN {
			case 4:
				wUI32(mem, destination, rUI32(mem, source))
			case 8:
				wUI64(mem, destination, rUI64(mem, source))
			case 1:
				mem[destination] = mem[source]
			case 2:
				wUI16(mem, destination, rUI16(mem, source))
			default:
				return machine.stopAt(stopSlow, pc, fp, sp)
			}
		case ir.OpcodeAddressIndexStatic:
			// One unsigned compare checks both ends (optimization 0007).
			index := rI32(mem, b)
			if uint32(index) >= in.InstrAux {
				return machine.stopAt(indexStop(index), pc, fp, sp)
			}
			wUI32(mem, c, a+uint32(index)*in.InstrN)
		case ir.OpcodeAddressIndex:
			index := rI32(mem, b)
			if uint32(index) >= in.InstrAux {
				return machine.stopAt(indexStop(index), pc, fp, sp)
			}
			wUI32(mem, c, rUI32(mem, a)+in.InstrM+uint32(index)*in.InstrN)
		case ir.OpcodeAddressLoad, ir.OpcodeAddressStore:
			// 4 bytes here, the other sizes and every error in the slow path.
			// More code here, or reading the opcode again, makes Go spill the
			// loop state.
			source, destination := a, c
			store := in.InstrD != 0
			if store {
				source = c
			}
			address := uint64(rUI32(mem, source)) + uint64(in.InstrM)
			if in.InstrN != 4 || address+4 > uint64(machine.machineHeapEnd) {
				return machine.stopAt(stopSlow, pc, fp, sp)
			}
			if source = uint32(address); store {
				source, destination = a, uint32(address)
			}
			wUI32(mem, destination, rUI32(mem, source))
		case ir.OpcodeBoolNot:
			wBool(mem, c, !rBool(mem, a))
		case ir.OpcodeBoolAnd:
			wBool(mem, c, rBool(mem, a) && rBool(mem, b))
		case ir.OpcodeBoolOr:
			wBool(mem, c, rBool(mem, a) || rBool(mem, b))
		case ir.OpcodeBoolEq:
			wBool(mem, c, rBool(mem, a) == rBool(mem, b))
		case ir.OpcodeBoolUneq:
			wBool(mem, c, rBool(mem, a) != rBool(mem, b))
		case ir.OpcodeI8Add, ir.OpcodeUI8Add:
			wI8(mem, c, rI8(mem, a)+rI8(mem, b))
		case ir.OpcodeI8Sub, ir.OpcodeUI8Sub:
			wI8(mem, c, rI8(mem, a)-rI8(mem, b))
		case ir.OpcodeI8Mul, ir.OpcodeUI8Mul:
			wI8(mem, c, rI8(mem, a)*rI8(mem, b))
		case ir.OpcodeI8Div:
			d := rI8(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI8(mem, c, rI8(mem, a)/d)
		case ir.OpcodeI8Mod:
			d := rI8(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI8(mem, c, rI8(mem, a)%d)
		case ir.OpcodeI8Neg:
			wI8(mem, c, -rI8(mem, a))
		case ir.OpcodeI8Abs:
			v := rI8(mem, a)
			sign := v >> 7
			wI8(mem, c, (v^sign)-sign)
		case ir.OpcodeI8Max:
			v0, v1 := rI8(mem, a), rI8(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wI8(mem, c, v0)
		case ir.OpcodeI8Min:
			v0, v1 := rI8(mem, a), rI8(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wI8(mem, c, v0)
		case ir.OpcodeI8Eq, ir.OpcodeUI8Eq:
			wBool(mem, c, rI8(mem, a) == rI8(mem, b))
		case ir.OpcodeI8Uneq, ir.OpcodeUI8Uneq:
			wBool(mem, c, rI8(mem, a) != rI8(mem, b))
		case ir.OpcodeI8Lt:
			wBool(mem, c, rI8(mem, a) < rI8(mem, b))
		case ir.OpcodeI8Lteq:
			wBool(mem, c, rI8(mem, a) <= rI8(mem, b))
		case ir.OpcodeI8Gt:
			wBool(mem, c, rI8(mem, a) > rI8(mem, b))
		case ir.OpcodeI8Gteq:
			wBool(mem, c, rI8(mem, a) >= rI8(mem, b))
		case ir.OpcodeI8BitAnd, ir.OpcodeUI8BitAnd:
			wI8(mem, c, rI8(mem, a)&rI8(mem, b))
		case ir.OpcodeI8BitOr, ir.OpcodeUI8BitOr:
			wI8(mem, c, rI8(mem, a)|rI8(mem, b))
		case ir.OpcodeI8BitXor, ir.OpcodeUI8BitXor:
			wI8(mem, c, rI8(mem, a)^rI8(mem, b))
		case ir.OpcodeI8BitClear, ir.OpcodeUI8BitClear:
			wI8(mem, c, rI8(mem, a)&^rI8(mem, b))
		case ir.OpcodeI8BitShl, ir.OpcodeUI8BitShl:
			wI8(mem, c, rI8(mem, a)<<uint8(rI8(mem, b)))
		case ir.OpcodeI8BitShr:
			wI8(mem, c, rI8(mem, a)>>uint8(rI8(mem, b)))
		case ir.OpcodeI16Add, ir.OpcodeUI16Add:
			wI16(mem, c, rI16(mem, a)+rI16(mem, b))
		case ir.OpcodeI16Sub, ir.OpcodeUI16Sub:
			wI16(mem, c, rI16(mem, a)-rI16(mem, b))
		case ir.OpcodeI16Mul, ir.OpcodeUI16Mul:
			wI16(mem, c, rI16(mem, a)*rI16(mem, b))
		case ir.OpcodeI16Div:
			d := rI16(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI16(mem, c, rI16(mem, a)/d)
		case ir.OpcodeI16Mod:
			d := rI16(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI16(mem, c, rI16(mem, a)%d)
		case ir.OpcodeI16Neg:
			wI16(mem, c, -rI16(mem, a))
		case ir.OpcodeI16Abs:
			v := rI16(mem, a)
			sign := v >> 15
			wI16(mem, c, (v^sign)-sign)
		case ir.OpcodeI16Max:
			v0, v1 := rI16(mem, a), rI16(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wI16(mem, c, v0)
		case ir.OpcodeI16Min:
			v0, v1 := rI16(mem, a), rI16(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wI16(mem, c, v0)
		case ir.OpcodeI16Eq, ir.OpcodeUI16Eq:
			wBool(mem, c, rI16(mem, a) == rI16(mem, b))
		case ir.OpcodeI16Uneq, ir.OpcodeUI16Uneq:
			wBool(mem, c, rI16(mem, a) != rI16(mem, b))
		case ir.OpcodeI16Lt:
			wBool(mem, c, rI16(mem, a) < rI16(mem, b))
		case ir.OpcodeI16Lteq:
			wBool(mem, c, rI16(mem, a) <= rI16(mem, b))
		case ir.OpcodeI16Gt:
			wBool(mem, c, rI16(mem, a) > rI16(mem, b))
		case ir.OpcodeI16Gteq:
			wBool(mem, c, rI16(mem, a) >= rI16(mem, b))
		case ir.OpcodeI16BitAnd, ir.OpcodeUI16BitAnd:
			wI16(mem, c, rI16(mem, a)&rI16(mem, b))
		case ir.OpcodeI16BitOr, ir.OpcodeUI16BitOr:
			wI16(mem, c, rI16(mem, a)|rI16(mem, b))
		case ir.OpcodeI16BitXor, ir.OpcodeUI16BitXor:
			wI16(mem, c, rI16(mem, a)^rI16(mem, b))
		case ir.OpcodeI16BitClear, ir.OpcodeUI16BitClear:
			wI16(mem, c, rI16(mem, a)&^rI16(mem, b))
		case ir.OpcodeI16BitShl, ir.OpcodeUI16BitShl:
			wI16(mem, c, rI16(mem, a)<<uint16(rI16(mem, b)))
		case ir.OpcodeI16BitShr:
			wI16(mem, c, rI16(mem, a)>>uint16(rI16(mem, b)))
		case ir.OpcodeI32Add, ir.OpcodeUI32Add:
			wI32(mem, c, rI32(mem, a)+rI32(mem, b))
		case ir.OpcodeI32Sub, ir.OpcodeUI32Sub:
			wI32(mem, c, rI32(mem, a)-rI32(mem, b))
		case ir.OpcodeI32Mul, ir.OpcodeUI32Mul:
			wI32(mem, c, rI32(mem, a)*rI32(mem, b))
		case ir.OpcodeI32Div:
			d := rI32(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI32(mem, c, rI32(mem, a)/d)
		case ir.OpcodeI32Mod:
			d := rI32(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI32(mem, c, rI32(mem, a)%d)
		case ir.OpcodeI32Neg:
			wI32(mem, c, -rI32(mem, a))
		case ir.OpcodeI32Abs:
			v := rI32(mem, a)
			sign := v >> 31
			wI32(mem, c, (v^sign)-sign)
		case ir.OpcodeI32Max:
			v0, v1 := rI32(mem, a), rI32(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wI32(mem, c, v0)
		case ir.OpcodeI32Min:
			v0, v1 := rI32(mem, a), rI32(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wI32(mem, c, v0)
		case ir.OpcodeI32Eq, ir.OpcodeUI32Eq:
			wBool(mem, c, rI32(mem, a) == rI32(mem, b))
		case ir.OpcodeI32Uneq, ir.OpcodeUI32Uneq:
			wBool(mem, c, rI32(mem, a) != rI32(mem, b))
		case ir.OpcodeI32Lt:
			wBool(mem, c, rI32(mem, a) < rI32(mem, b))
		case ir.OpcodeI32Lteq:
			wBool(mem, c, rI32(mem, a) <= rI32(mem, b))
		case ir.OpcodeI32Gt:
			wBool(mem, c, rI32(mem, a) > rI32(mem, b))
		case ir.OpcodeI32Gteq:
			wBool(mem, c, rI32(mem, a) >= rI32(mem, b))
		case ir.OpcodeI32BitAnd, ir.OpcodeUI32BitAnd:
			wI32(mem, c, rI32(mem, a)&rI32(mem, b))
		case ir.OpcodeI32BitOr, ir.OpcodeUI32BitOr:
			wI32(mem, c, rI32(mem, a)|rI32(mem, b))
		case ir.OpcodeI32BitXor, ir.OpcodeUI32BitXor:
			wI32(mem, c, rI32(mem, a)^rI32(mem, b))
		case ir.OpcodeI32BitClear, ir.OpcodeUI32BitClear:
			wI32(mem, c, rI32(mem, a)&^rI32(mem, b))
		case ir.OpcodeI32BitShl, ir.OpcodeUI32BitShl:
			wI32(mem, c, rI32(mem, a)<<uint32(rI32(mem, b)))
		case ir.OpcodeI32BitShr:
			wI32(mem, c, rI32(mem, a)>>uint32(rI32(mem, b)))
		case ir.OpcodeI64Add, ir.OpcodeUI64Add:
			wI64(mem, c, rI64(mem, a)+rI64(mem, b))
		case ir.OpcodeI64Sub, ir.OpcodeUI64Sub:
			wI64(mem, c, rI64(mem, a)-rI64(mem, b))
		case ir.OpcodeI64Mul, ir.OpcodeUI64Mul:
			wI64(mem, c, rI64(mem, a)*rI64(mem, b))
		case ir.OpcodeI64Div:
			d := rI64(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI64(mem, c, rI64(mem, a)/d)
		case ir.OpcodeI64Mod:
			d := rI64(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wI64(mem, c, rI64(mem, a)%d)
		case ir.OpcodeI64Neg:
			wI64(mem, c, -rI64(mem, a))
		case ir.OpcodeI64Abs:
			v := rI64(mem, a)
			sign := v >> 63
			wI64(mem, c, (v^sign)-sign)
		case ir.OpcodeI64Max:
			v0, v1 := rI64(mem, a), rI64(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wI64(mem, c, v0)
		case ir.OpcodeI64Min:
			v0, v1 := rI64(mem, a), rI64(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wI64(mem, c, v0)
		case ir.OpcodeI64Eq, ir.OpcodeUI64Eq:
			wBool(mem, c, rI64(mem, a) == rI64(mem, b))
		case ir.OpcodeI64Uneq, ir.OpcodeUI64Uneq:
			wBool(mem, c, rI64(mem, a) != rI64(mem, b))
		case ir.OpcodeI64Lt:
			wBool(mem, c, rI64(mem, a) < rI64(mem, b))
		case ir.OpcodeI64Lteq:
			wBool(mem, c, rI64(mem, a) <= rI64(mem, b))
		case ir.OpcodeI64Gt:
			wBool(mem, c, rI64(mem, a) > rI64(mem, b))
		case ir.OpcodeI64Gteq:
			wBool(mem, c, rI64(mem, a) >= rI64(mem, b))
		case ir.OpcodeI64BitAnd, ir.OpcodeUI64BitAnd:
			wI64(mem, c, rI64(mem, a)&rI64(mem, b))
		case ir.OpcodeI64BitOr, ir.OpcodeUI64BitOr:
			wI64(mem, c, rI64(mem, a)|rI64(mem, b))
		case ir.OpcodeI64BitXor, ir.OpcodeUI64BitXor:
			wI64(mem, c, rI64(mem, a)^rI64(mem, b))
		case ir.OpcodeI64BitClear, ir.OpcodeUI64BitClear:
			wI64(mem, c, rI64(mem, a)&^rI64(mem, b))
		case ir.OpcodeI64BitShl, ir.OpcodeUI64BitShl:
			wI64(mem, c, rI64(mem, a)<<uint64(rI64(mem, b)))
		case ir.OpcodeI64BitShr:
			wI64(mem, c, rI64(mem, a)>>uint64(rI64(mem, b)))
		case ir.OpcodeUI8Div:
			d := rUI8(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI8(mem, c, rUI8(mem, a)/d)
		case ir.OpcodeUI8Mod:
			d := rUI8(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI8(mem, c, rUI8(mem, a)%d)
		case ir.OpcodeUI8Max:
			v0, v1 := rUI8(mem, a), rUI8(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wUI8(mem, c, v0)
		case ir.OpcodeUI8Min:
			v0, v1 := rUI8(mem, a), rUI8(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wUI8(mem, c, v0)
		case ir.OpcodeUI8Lt:
			wBool(mem, c, rUI8(mem, a) < rUI8(mem, b))
		case ir.OpcodeUI8Lteq:
			wBool(mem, c, rUI8(mem, a) <= rUI8(mem, b))
		case ir.OpcodeUI8Gt:
			wBool(mem, c, rUI8(mem, a) > rUI8(mem, b))
		case ir.OpcodeUI8Gteq:
			wBool(mem, c, rUI8(mem, a) >= rUI8(mem, b))
		case ir.OpcodeUI8BitShr:
			wUI8(mem, c, rUI8(mem, a)>>uint8(rUI8(mem, b)))
		case ir.OpcodeUI16Div:
			d := rUI16(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI16(mem, c, rUI16(mem, a)/d)
		case ir.OpcodeUI16Mod:
			d := rUI16(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI16(mem, c, rUI16(mem, a)%d)
		case ir.OpcodeUI16Max:
			v0, v1 := rUI16(mem, a), rUI16(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wUI16(mem, c, v0)
		case ir.OpcodeUI16Min:
			v0, v1 := rUI16(mem, a), rUI16(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wUI16(mem, c, v0)
		case ir.OpcodeUI16Lt:
			wBool(mem, c, rUI16(mem, a) < rUI16(mem, b))
		case ir.OpcodeUI16Lteq:
			wBool(mem, c, rUI16(mem, a) <= rUI16(mem, b))
		case ir.OpcodeUI16Gt:
			wBool(mem, c, rUI16(mem, a) > rUI16(mem, b))
		case ir.OpcodeUI16Gteq:
			wBool(mem, c, rUI16(mem, a) >= rUI16(mem, b))
		case ir.OpcodeUI16BitShr:
			wUI16(mem, c, rUI16(mem, a)>>uint16(rUI16(mem, b)))
		case ir.OpcodeUI32Div:
			d := rUI32(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI32(mem, c, rUI32(mem, a)/d)
		case ir.OpcodeUI32Mod:
			d := rUI32(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI32(mem, c, rUI32(mem, a)%d)
		case ir.OpcodeUI32Max:
			v0, v1 := rUI32(mem, a), rUI32(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wUI32(mem, c, v0)
		case ir.OpcodeUI32Min:
			v0, v1 := rUI32(mem, a), rUI32(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wUI32(mem, c, v0)
		case ir.OpcodeUI32Lt:
			wBool(mem, c, rUI32(mem, a) < rUI32(mem, b))
		case ir.OpcodeUI32Lteq:
			wBool(mem, c, rUI32(mem, a) <= rUI32(mem, b))
		case ir.OpcodeUI32Gt:
			wBool(mem, c, rUI32(mem, a) > rUI32(mem, b))
		case ir.OpcodeUI32Gteq:
			wBool(mem, c, rUI32(mem, a) >= rUI32(mem, b))
		case ir.OpcodeUI32BitShr:
			wUI32(mem, c, rUI32(mem, a)>>uint32(rUI32(mem, b)))
		case ir.OpcodeUI64Div:
			d := rUI64(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI64(mem, c, rUI64(mem, a)/d)
		case ir.OpcodeUI64Mod:
			d := rUI64(mem, b)
			if d == 0 {
				return machine.stopAt(StopDivideByZero, pc, fp, sp)
			}
			wUI64(mem, c, rUI64(mem, a)%d)
		case ir.OpcodeUI64Max:
			v0, v1 := rUI64(mem, a), rUI64(mem, b)
			if v1 > v0 {
				v0 = v1
			}
			wUI64(mem, c, v0)
		case ir.OpcodeUI64Min:
			v0, v1 := rUI64(mem, a), rUI64(mem, b)
			if v1 < v0 {
				v0 = v1
			}
			wUI64(mem, c, v0)
		case ir.OpcodeUI64Lt:
			wBool(mem, c, rUI64(mem, a) < rUI64(mem, b))
		case ir.OpcodeUI64Lteq:
			wBool(mem, c, rUI64(mem, a) <= rUI64(mem, b))
		case ir.OpcodeUI64Gt:
			wBool(mem, c, rUI64(mem, a) > rUI64(mem, b))
		case ir.OpcodeUI64Gteq:
			wBool(mem, c, rUI64(mem, a) >= rUI64(mem, b))
		case ir.OpcodeUI64BitShr:
			wUI64(mem, c, rUI64(mem, a)>>uint64(rUI64(mem, b)))
		case ir.OpcodeF32Add:
			wF32(mem, c, rF32(mem, a)+rF32(mem, b))
		case ir.OpcodeF32Sub:
			wF32(mem, c, rF32(mem, a)-rF32(mem, b))
		case ir.OpcodeF32Mul:
			wF32(mem, c, rF32(mem, a)*rF32(mem, b))
		case ir.OpcodeF32Div:
			wF32(mem, c, rF32(mem, a)/rF32(mem, b))
		case ir.OpcodeF32Neg:
			wF32(mem, c, -rF32(mem, a))
		case ir.OpcodeF32Abs:
			wF32(mem, c, float32(math.Abs(float64(rF32(mem, a)))))
		case ir.OpcodeF32Eq:
			wBool(mem, c, rF32(mem, a) == rF32(mem, b))
		case ir.OpcodeF32Uneq:
			wBool(mem, c, rF32(mem, a) != rF32(mem, b))
		case ir.OpcodeF32Lt:
			wBool(mem, c, rF32(mem, a) < rF32(mem, b))
		case ir.OpcodeF32Lteq:
			wBool(mem, c, rF32(mem, a) <= rF32(mem, b))
		case ir.OpcodeF32Gt:
			wBool(mem, c, rF32(mem, a) > rF32(mem, b))
		case ir.OpcodeF32Gteq:
			wBool(mem, c, rF32(mem, a) >= rF32(mem, b))
		case ir.OpcodeF64Add:
			wF64(mem, c, rF64(mem, a)+rF64(mem, b))
		case ir.OpcodeF64Sub:
			wF64(mem, c, rF64(mem, a)-rF64(mem, b))
		case ir.OpcodeF64Mul:
			wF64(mem, c, rF64(mem, a)*rF64(mem, b))
		case ir.OpcodeF64Div:
			wF64(mem, c, rF64(mem, a)/rF64(mem, b))
		case ir.OpcodeF64Neg:
			wF64(mem, c, -rF64(mem, a))
		case ir.OpcodeF64Abs:
			wF64(mem, c, math.Abs(rF64(mem, a)))
		case ir.OpcodeF64Eq:
			wBool(mem, c, rF64(mem, a) == rF64(mem, b))
		case ir.OpcodeF64Uneq:
			wBool(mem, c, rF64(mem, a) != rF64(mem, b))
		case ir.OpcodeF64Lt:
			wBool(mem, c, rF64(mem, a) < rF64(mem, b))
		case ir.OpcodeF64Lteq:
			wBool(mem, c, rF64(mem, a) <= rF64(mem, b))
		case ir.OpcodeF64Gt:
			wBool(mem, c, rF64(mem, a) > rF64(mem, b))
		case ir.OpcodeF64Gteq:
			wBool(mem, c, rF64(mem, a) >= rF64(mem, b))
		case ir.OpcodeI8ToI16, ir.OpcodeI8ToUI16:
			wI16(mem, c, int16(rI8(mem, a)))
		case ir.OpcodeI8ToI32, ir.OpcodeI8ToUI32:
			wI32(mem, c, int32(rI8(mem, a)))
		case ir.OpcodeI8ToI64, ir.OpcodeI8ToUI64:
			wI64(mem, c, int64(rI8(mem, a)))
		case ir.OpcodeI8ToUI8:
			wUI8(mem, c, uint8(rI8(mem, a)))
		case ir.OpcodeI8ToF32:
			wF32(mem, c, float32(rI8(mem, a)))
		case ir.OpcodeI8ToF64:
			wF64(mem, c, float64(rI8(mem, a)))
		case ir.OpcodeI16ToI8, ir.OpcodeI16ToUI8:
			wI8(mem, c, int8(rI16(mem, a)))
		case ir.OpcodeI16ToI32, ir.OpcodeI16ToUI32:
			wI32(mem, c, int32(rI16(mem, a)))
		case ir.OpcodeI16ToI64, ir.OpcodeI16ToUI64:
			wI64(mem, c, int64(rI16(mem, a)))
		case ir.OpcodeI16ToUI16:
			wUI16(mem, c, uint16(rI16(mem, a)))
		case ir.OpcodeI16ToF32:
			wF32(mem, c, float32(rI16(mem, a)))
		case ir.OpcodeI16ToF64:
			wF64(mem, c, float64(rI16(mem, a)))
		case ir.OpcodeI32ToI8, ir.OpcodeI32ToUI8:
			wI8(mem, c, int8(rI32(mem, a)))
		case ir.OpcodeI32ToI16, ir.OpcodeI32ToUI16:
			wI16(mem, c, int16(rI32(mem, a)))
		case ir.OpcodeI32ToI64, ir.OpcodeI32ToUI64:
			wI64(mem, c, int64(rI32(mem, a)))
		case ir.OpcodeI32ToUI32:
			wUI32(mem, c, uint32(rI32(mem, a)))
		case ir.OpcodeI32ToF32:
			wF32(mem, c, float32(rI32(mem, a)))
		case ir.OpcodeI32ToF64:
			wF64(mem, c, float64(rI32(mem, a)))
		case ir.OpcodeI64ToI8, ir.OpcodeI64ToUI8:
			wI8(mem, c, int8(rI64(mem, a)))
		case ir.OpcodeI64ToI16, ir.OpcodeI64ToUI16:
			wI16(mem, c, int16(rI64(mem, a)))
		case ir.OpcodeI64ToI32, ir.OpcodeI64ToUI32:
			wI32(mem, c, int32(rI64(mem, a)))
		case ir.OpcodeI64ToUI64:
			wUI64(mem, c, uint64(rI64(mem, a)))
		case ir.OpcodeI64ToF32:
			wF32(mem, c, float32(rI64(mem, a)))
		case ir.OpcodeI64ToF64:
			wF64(mem, c, float64(rI64(mem, a)))
		case ir.OpcodeUI8ToI8:
			wI8(mem, c, int8(rUI8(mem, a)))
		case ir.OpcodeUI8ToI16, ir.OpcodeUI8ToUI16:
			wI16(mem, c, int16(rUI8(mem, a)))
		case ir.OpcodeUI8ToI32, ir.OpcodeUI8ToUI32:
			wI32(mem, c, int32(rUI8(mem, a)))
		case ir.OpcodeUI8ToI64, ir.OpcodeUI8ToUI64:
			wI64(mem, c, int64(rUI8(mem, a)))
		case ir.OpcodeUI8ToF32:
			wF32(mem, c, float32(rUI8(mem, a)))
		case ir.OpcodeUI8ToF64:
			wF64(mem, c, float64(rUI8(mem, a)))
		case ir.OpcodeUI16ToI8, ir.OpcodeUI16ToUI8:
			wI8(mem, c, int8(rUI16(mem, a)))
		case ir.OpcodeUI16ToI16:
			wI16(mem, c, int16(rUI16(mem, a)))
		case ir.OpcodeUI16ToI32, ir.OpcodeUI16ToUI32:
			wI32(mem, c, int32(rUI16(mem, a)))
		case ir.OpcodeUI16ToI64, ir.OpcodeUI16ToUI64:
			wI64(mem, c, int64(rUI16(mem, a)))
		case ir.OpcodeUI16ToF32:
			wF32(mem, c, float32(rUI16(mem, a)))
		case ir.OpcodeUI16ToF64:
			wF64(mem, c, float64(rUI16(mem, a)))
		case ir.OpcodeUI32ToI8, ir.OpcodeUI32ToUI8:
			wI8(mem, c, int8(rUI32(mem, a)))
		case ir.OpcodeUI32ToI16, ir.OpcodeUI32ToUI16:
			wI16(mem, c, int16(rUI32(mem, a)))
		case ir.OpcodeUI32ToI32:
			wI32(mem, c, int32(rUI32(mem, a)))
		case ir.OpcodeUI32ToI64, ir.OpcodeUI32ToUI64:
			wI64(mem, c, int64(rUI32(mem, a)))
		case ir.OpcodeUI32ToF32:
			wF32(mem, c, float32(rUI32(mem, a)))
		case ir.OpcodeUI32ToF64:
			wF64(mem, c, float64(rUI32(mem, a)))
		case ir.OpcodeUI64ToI8, ir.OpcodeUI64ToUI8:
			wI8(mem, c, int8(rUI64(mem, a)))
		case ir.OpcodeUI64ToI16, ir.OpcodeUI64ToUI16:
			wI16(mem, c, int16(rUI64(mem, a)))
		case ir.OpcodeUI64ToI32, ir.OpcodeUI64ToUI32:
			wI32(mem, c, int32(rUI64(mem, a)))
		case ir.OpcodeUI64ToI64:
			wI64(mem, c, int64(rUI64(mem, a)))
		case ir.OpcodeUI64ToF32:
			wF32(mem, c, float32(rUI64(mem, a)))
		case ir.OpcodeUI64ToF64:
			wF64(mem, c, float64(rUI64(mem, a)))
		case ir.OpcodeF32ToI8:
			wI8(mem, c, int8(rF32(mem, a)))
		case ir.OpcodeF32ToI16:
			wI16(mem, c, int16(rF32(mem, a)))
		case ir.OpcodeF32ToI32:
			wI32(mem, c, int32(rF32(mem, a)))
		case ir.OpcodeF32ToI64:
			wI64(mem, c, int64(rF32(mem, a)))
		case ir.OpcodeF32ToUI8:
			wUI8(mem, c, uint8(rF32(mem, a)))
		case ir.OpcodeF32ToUI16:
			wUI16(mem, c, uint16(rF32(mem, a)))
		case ir.OpcodeF32ToUI32:
			wUI32(mem, c, uint32(rF32(mem, a)))
		case ir.OpcodeF32ToUI64:
			wUI64(mem, c, uint64(rF32(mem, a)))
		case ir.OpcodeF32ToF64:
			wF64(mem, c, float64(rF32(mem, a)))
		case ir.OpcodeF64ToI8:
			wI8(mem, c, int8(rF64(mem, a)))
		case ir.OpcodeF64ToI16:
			wI16(mem, c, int16(rF64(mem, a)))
		case ir.OpcodeF64ToI32:
			wI32(mem, c, int32(rF64(mem, a)))
		case ir.OpcodeF64ToI64:
			wI64(mem, c, int64(rF64(mem, a)))
		case ir.OpcodeF64ToUI8:
			wUI8(mem, c, uint8(rF64(mem, a)))
		case ir.OpcodeF64ToUI16:
			wUI16(mem, c, uint16(rF64(mem, a)))
		case ir.OpcodeF64ToUI32:
			wUI32(mem, c, uint32(rF64(mem, a)))
		case ir.OpcodeF64ToUI64:
			wUI64(mem, c, uint64(rF64(mem, a)))
		case ir.OpcodeF64ToF32:
			wF32(mem, c, float32(rF64(mem, a)))
		case ir.OpcodeI8BitNot, ir.OpcodeUI8BitNot:
			wI8(mem, c, ^rI8(mem, a))
		case ir.OpcodeI16BitNot, ir.OpcodeUI16BitNot:
			wI16(mem, c, ^rI16(mem, a))
		case ir.OpcodeI32BitNot, ir.OpcodeUI32BitNot:
			wI32(mem, c, ^rI32(mem, a))
		case ir.OpcodeI64BitNot, ir.OpcodeUI64BitNot:
			wI64(mem, c, ^rI64(mem, a))
		case ir.OpcodeF64Bits, ir.OpcodeF64OfBits:
			wUI64(mem, c, rUI64(mem, a))
		case ir.OpcodeF32Bits, ir.OpcodeF32OfBits:
			wUI32(mem, c, rUI32(mem, a))
		default:
			if ir.OpcodeHostAbi(in.InstrOpcode) || ir.OpcodeClock(in.InstrOpcode) {
				return machine.stopAt(stopHostAbi, pc, fp, sp)
			}
			return machine.stopAt(stopSlow, pc, fp, sp)
		}
	}
}

// slow runs the instruction at MachinePc that the loop handed over, the ones
// that call into Go: prints, test, float mod, max and min and the float
// math of package math. It returns stopSlow to go on, or a stop.
// VIOLATION HOST-095: M, sin, pow and others of Go differ by processor in the last bit, needs one own implementation.
func (machine *Machine) slow() Stop {
	if cap(machine.MachineOutput)-len(machine.MachineOutput) < machinePrintMax {
		return StopOutputFull
	}
	mem := machine.MachineMemory
	fp := machine.MachineFramePointer
	in := &machine.MachineImage.ImageFuncs[machine.MachineFunction].FuncCode[machine.MachinePc]
	mode := uint32(in.InstrMode)
	a := in.InstrA + fp&-(mode&1)
	b := in.InstrB + fp&-(mode>>1&1)
	c := in.InstrC + fp&-(mode>>2&1)
	machine.machineResumePc = machine.MachinePc + 1
	switch in.InstrOpcode {
	case ir.OpcodeMove:
		copy(mem[c:c+in.InstrN], mem[a:a+in.InstrN])
	case ir.OpcodeCallArg:
		sp := machine.MachineStackPointer
		copy(mem[sp+in.InstrC:sp+in.InstrC+in.InstrN], mem[a:a+in.InstrN])
	case ir.OpcodeCallResult:
		sp := machine.MachineStackPointer
		copy(mem[c:c+in.InstrN], mem[sp+in.InstrA:sp+in.InstrA+in.InstrN])
	case ir.OpcodeAddressLoad:
		source, valid := machine.address(rUI32(mem, a), in.InstrM, in.InstrN)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		copy(mem[c:c+in.InstrN], mem[source:source+in.InstrN])
	case ir.OpcodeAddressStore:
		destination, valid := machine.address(rUI32(mem, c), in.InstrM, in.InstrN)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		copy(mem[destination:destination+in.InstrN], mem[a:a+in.InstrN])
	case ir.OpcodeAddressDerefStatic:
		pointer, valid := machine.pointerAddress(rPointer(mem, a))
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		wUI32(mem, c, pointer)
	case ir.OpcodeAddressDeref:
		address, valid := machine.address(rUI32(mem, a), in.InstrM, machinePointerSizeBytes)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		pointer, valid := machine.pointerAddress(rPointer(mem, address))
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		wUI32(mem, c, pointer)
	case ir.OpcodeAddressSliceIndexStatic:
		return machine.sliceIndex(a, b, c, in.InstrN)
	case ir.OpcodeAddressSliceIndex:
		slot, valid := machine.address(rUI32(mem, a), in.InstrM, machinePointerSizeBytes)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		return machine.sliceIndex(slot, b, c, in.InstrN)
	case ir.OpcodeSliceLength:
		elementCount, valid := machine.sliceLength(rPointer(mem, a))
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		wI32(mem, c, int32(elementCount))
	case ir.OpcodeStrLength:
		textSizeBytes, valid := machine.stringLength(a)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		wI32(mem, c, textSizeBytes)
	case ir.OpcodeI32Constant:
		wUI32(mem, c, in.InstrM)
	case ir.OpcodeSliceAppend:
		return machine.sliceAppend(in, a, b, c)
	case ir.OpcodeHeapEscapedAllocate:
		return machine.escapedAllocate(a, in.InstrN)
	case ir.OpcodeHeapCollect:
		machine.heapCollect()
	case ir.OpcodeStrEqual, ir.OpcodeStrOrdering, ir.OpcodeTestStrEqual:
		first, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		second, valid := memoryStrRead(mem, b, machine.machineHeapEnd)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		switch in.InstrOpcode {
		case ir.OpcodeStrEqual:
			wBool(mem, c, bytes.Equal(first, second))
		case ir.OpcodeStrOrdering:
			wI32(mem, c, int32(bytes.Compare(first, second)))
		default:
			if !bytes.Equal(first, second) {
				machine.MachineTestFailures++
				return StopTestFailed
			}
		}
	case ir.OpcodeStrEqualByPointer:
		wBool(mem, c, rPointer(mem, a) == rPointer(mem, b))
	case ir.OpcodeStrIndex:
		strText, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		substr, valid := memoryStrRead(mem, b, machine.machineHeapEnd)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		wI32(mem, c, int32(bytes.Index(strText, substr)))
	case ir.OpcodeStrParseI32, ir.OpcodeStrParseI64, ir.OpcodeStrParseF64:
		return machine.strParse(in.InstrOpcode, a, c)
	case ir.OpcodeOsExit:
		machine.MachineExitCode = rI32(mem, a)
		return machine.slowStop(StopProgramExit)
	case ir.OpcodeStrConcatenation:
		return machine.strConcatenate(a, b, c)
	case ir.OpcodeSliceOfStr:
		return machine.sliceOfStr(a, c)
	case ir.OpcodeFormatSubstr:
		return machine.formatSubstr(a, b, c)
	case ir.OpcodeFormatText:
		machine.formatAppend(machine.MachineImage.ImageText[in.InstrN : in.InstrN+in.InstrM])
	case ir.OpcodeFormatValue:
		// slow keeps machinePrintMax bytes free in the output, room for one
		// formatted value, which formatAppend copies to the heap.
		out := machine.MachineOutput
		machine.formatAppend(printValue(out[len(out):], mem, a, valuetypes.Code(in.InstrM), byte(in.InstrN)))
	case ir.OpcodeFormatStr:
		strText, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		machine.formatAppend(strText)
	case ir.OpcodeStrOfFormat:
		return machine.strOfFormat(c)
	case ir.OpcodePrintPlan, ir.OpcodeFormatPlan:
		return machine.printPlanRun(in, a)
	case ir.OpcodeAddressOf:
		wPointer(mem, c, a)
	case ir.OpcodeAddressPointer:
		address := rUI32(mem, a) + in.InstrM
		if in.InstrN != 0 && address >= machine.machineDataEnd+uint32(valuetypes.ObjectHeaderSizeBytes) && address < machine.machineHeapEnd {
			// A pointer into a heap object is the address less the header, as
			// PointerOfAddress makes it.
			address -= uint32(valuetypes.ObjectHeaderSizeBytes)
		}
		wPointer(mem, c, address)
	case ir.OpcodePrintText:
		return machine.printBytes(machine.MachineImage.ImageText[in.InstrN:in.InstrN+in.InstrM], ir.PrintStrModeRaw)
	case ir.OpcodePrintStr:
		strText, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
		if !valid {
			return machine.slowStop(StopAddressInvalid)
		}
		return machine.printBytes(strText, ir.PrintStrMode(in.InstrN))
	case ir.OpcodeOutputHandOff:
		return StopOutputFull
	case ir.OpcodeOutputFlush:
		return StopOutputFlush
	case ir.OpcodeCipherHashStateNew:
		hashState, free := machine.MachineRunState.HashStateMng.HashStateNew()
		if !free {
			return machine.slowStop(StopCipherHashStateTableFull)
		}
		wI32(mem, machine.MachineStackPointer, hashState)
	case ir.OpcodeCipherHashStateRelease:
		if !machine.MachineRunState.HashStateMng.HashStateIndexRelease(rI32(mem, machine.MachineStackPointer)) {
			return machine.slowStop(StopCipherHashStateInvalid)
		}
	case ir.OpcodeNetUpdate, ir.OpcodeNetReadyCount, ir.OpcodeNetReadyNext, ir.OpcodeNetClock, ir.OpcodeNetRead, ir.OpcodeNetWrite, ir.OpcodeNetClose, ir.OpcodeNetTimeoutSet, ir.OpcodeNetTCPListen, ir.OpcodeNetTCPDial, ir.OpcodeNetUDPListen, ir.OpcodeNetUDPDial, ir.OpcodeNetUDPReadFrom, ir.OpcodeNetUDPWriteTo, ir.OpcodeNetUDPPeerResolve, ir.OpcodeNetWriteWaitSet, ir.OpcodeNetReadPauseSet:
		if !machine.netOpcodeShownRun(in.InstrOpcode, machine.MachineStackPointer) {
			return machine.slowStop(StopNetReplayRecordMismatch)
		}
	case ir.OpcodeFileClose, ir.OpcodeFileSeek, ir.OpcodeFileSync, ir.OpcodeFileCreate, ir.OpcodeFileReadAllText, ir.OpcodeFileWriteStr, ir.OpcodeFileWriteUI8Slice, ir.OpcodeFileRemove:
		previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostCommandExecute)
		stop := machine.fileOpcodeRun(in.InstrOpcode, mem, machine.MachineStackPointer)
		machine.MachineRunState.CxRunStateCodeSet(previous)
		return stop
	case ir.OpcodeExtensionCall:
		previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostCommandExecute)
		ran := machine.MachineExtensionCall != nil && machine.MachineExtensionCall(in.InstrN, mem, machine.MachineStackPointer)
		machine.MachineRunState.CxRunStateCodeSet(previous)
		if !ran {
			return machine.slowStop(StopOpcodeInvalid)
		}
	case ir.OpcodeOldLoopOperatorRun:
		// The operator writes to the host directly, after what vm printed.
		if len(machine.MachineOutput) > 0 {
			machine.machineResumePc = machine.MachinePc
			return StopOutputFlush
		}
		if machine.MachineOldLoopOperatorRun == nil {
			return machine.slowStop(StopOpcodeInvalid)
		}
		if stop := machine.MachineOldLoopOperatorRun(machine, in.InstrN, in.InstrM); stop != StopReturn {
			return machine.slowStop(stop)
		}
	case ir.OpcodeFunctionValueCall:
		return machine.functionValueCall(rI64(mem, a), in.InstrN)
	case ir.OpcodeOsprocRun:
		previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostAnswerWait)
		stop := machine.osprocRun(machine.MachineStackPointer)
		machine.MachineRunState.CxRunStateCodeSet(previous)
		return stop
	case ir.OpcodeTerminalInputLineRead:
		// A prompt printed before the read reaches the terminal first.
		if len(machine.MachineOutput) > 0 {
			machine.machineResumePc = machine.MachinePc
			return StopOutputFlush
		}
		previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeInputWait)
		terminalOpcodeRun(machine.MachineTerminal, in.InstrOpcode, mem, machine.MachineStackPointer)
		machine.MachineRunState.CxRunStateCodeSet(previous)
	case ir.OpcodeTerminalArgCount, ir.OpcodeTerminalArgRead:
		previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostCommandExecute)
		terminalOpcodeRun(machine.MachineTerminal, in.InstrOpcode, mem, machine.MachineStackPointer)
		machine.MachineRunState.CxRunStateCodeSet(previous)
	case ir.OpcodeReflectCxTypeOfValueGet, ir.OpcodeReflectCxTypeKindGet, ir.OpcodeReflectCxTypeNameGet, ir.OpcodeReflectCxTypeSizeInBytesGet,
		ir.OpcodeReflectCxTypeAlignmentInBytesGet, ir.OpcodeReflectCxStructFieldCountGet, ir.OpcodeReflectCxStructFieldNameGet,
		ir.OpcodeReflectCxStructFieldTypeGet, ir.OpcodeReflectCxStructFieldOffsetInBytesGet, ir.OpcodeReflectCxStructFieldOrdinalByNameGet,
		ir.OpcodeReflectCxStructFieldValueRead, ir.OpcodeReflectCxStructFieldValueWrite, ir.OpcodeReflectCxStructMethodCountGet,
		ir.OpcodeReflectCxStructMethodNameGet, ir.OpcodeReflectCxStructMethodFunctionGet, ir.OpcodeReflectCxArrayLengthGet,
		ir.OpcodeReflectCxArrayElementTypeGet, ir.OpcodeReflectCxSliceElementTypeGet, ir.OpcodeReflectCxPointerElementTypeGet,
		ir.OpcodeReflectCxFunctionNameGet, ir.OpcodeReflectCxFunctionInputCountGet, ir.OpcodeReflectCxFunctionInputTypeGet,
		ir.OpcodeReflectCxFunctionOutputCountGet, ir.OpcodeReflectCxFunctionOutputTypeGet, ir.OpcodeReflectCxStringPoolTextRead:
		reflectOpcodeRun(in.InstrOpcode, mem, machine.MachineStackPointer, in.InstrAux, in.InstrN)
	case ir.OpcodeSerializeCxSerializeEncodedSizeInBytesGet, ir.OpcodeSerializeCxSerializeValueEncode, ir.OpcodeSerializeCxSerializeValueDecode:
		serializeOpcodeRun(in.InstrOpcode, mem, machine.MachineStackPointer, in.InstrAux, machine.programMemorySizeBytes(in.InstrAux))
	case ir.OpcodeMetaCxStructDefinitionBegin, ir.OpcodeMetaCxStructDefinitionFieldAppend, ir.OpcodeMetaCxStructDefinitionMethodAppend,
		ir.OpcodeMetaCxStructDefinitionFinish, ir.OpcodeMetaCxArrayTypeCreate, ir.OpcodeMetaCxSliceTypeCreate, ir.OpcodeMetaCxPointerTypeCreate,
		ir.OpcodeMetaCxFunctionDefinitionBegin, ir.OpcodeMetaCxFunctionDefinitionInputAppend, ir.OpcodeMetaCxFunctionDefinitionOutputAppend,
		ir.OpcodeMetaCxFunctionDefinitionFinish, ir.OpcodeMetaCxPackageDefinitionBegin, ir.OpcodeMetaCxPackageDefinitionFinish,
		ir.OpcodeMetaCxPackageDefinitionNameGet, ir.OpcodeMetaCxStringPoolTextAppend:
		metaOpcodeRun(in.InstrOpcode, mem, machine.MachineStackPointer, in.InstrAux)
	case ir.OpcodeCxirCxProgramImageRun:
		previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeImageEndWait)
		stop := machine.cxirRun()
		machine.MachineRunState.CxRunStateCodeSet(previous)
		return stop
	case ir.OpcodePrintValue:
		machine.MachineOutput = printValue(machine.MachineOutput, mem, a, valuetypes.Code(in.InstrM), byte(in.InstrN))
	case ir.OpcodeTestEqual:
		if !bytes.Equal(mem[a:a+in.InstrN], mem[b:b+in.InstrM]) {
			machine.MachineTestFailures++
			return StopTestFailed
		}
	case ir.OpcodeBoolPrint:
		machine.MachineOutput = strconv.AppendBool(machine.MachineOutput, rBool(mem, a))
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeI8Print:
		machine.MachineOutput = strconv.AppendInt(machine.MachineOutput, int64(rI8(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeI16Print:
		machine.MachineOutput = strconv.AppendInt(machine.MachineOutput, int64(rI16(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeI32Print:
		machine.MachineOutput = strconv.AppendInt(machine.MachineOutput, int64(rI32(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeI64Print:
		machine.MachineOutput = strconv.AppendInt(machine.MachineOutput, int64(rI64(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeUI8Print:
		machine.MachineOutput = strconv.AppendUint(machine.MachineOutput, uint64(rUI8(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeUI16Print:
		machine.MachineOutput = strconv.AppendUint(machine.MachineOutput, uint64(rUI16(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeUI32Print:
		machine.MachineOutput = strconv.AppendUint(machine.MachineOutput, uint64(rUI32(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeUI64Print:
		machine.MachineOutput = strconv.AppendUint(machine.MachineOutput, uint64(rUI64(mem, a)), 10)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeF32Mod:
		wF32(mem, c, float32(math.Mod(float64(rF32(mem, a)), float64(rF32(mem, b)))))
	case ir.OpcodeF32Max:
		wF32(mem, c, float32(math.Max(float64(rF32(mem, a)), float64(rF32(mem, b)))))
	case ir.OpcodeF32Min:
		wF32(mem, c, float32(math.Min(float64(rF32(mem, a)), float64(rF32(mem, b)))))
	case ir.OpcodeF32Print:
		machine.MachineOutput = strconv.AppendFloat(machine.MachineOutput, float64(rF32(mem, a)), 'g', -1, 32)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeF64Mod:
		wF64(mem, c, math.Mod(rF64(mem, a), rF64(mem, b)))
	case ir.OpcodeF64Max:
		wF64(mem, c, math.Max(rF64(mem, a), rF64(mem, b)))
	case ir.OpcodeF64Min:
		wF64(mem, c, math.Min(rF64(mem, a), rF64(mem, b)))
	case ir.OpcodeF64Print:
		machine.MachineOutput = strconv.AppendFloat(machine.MachineOutput, float64(rF64(mem, a)), 'g', -1, 64)
		machine.MachineOutput = append(machine.MachineOutput, '\n')
	case ir.OpcodeF32Isnan:
		wBool(mem, c, math.IsNaN(float64(rF32(mem, a))))
	case ir.OpcodeF32Pow:
		wF32(mem, c, float32(math.Pow(float64(rF32(mem, a)), float64(rF32(mem, b)))))
	case ir.OpcodeF32Atan2:
		wF32(mem, c, float32(math.Atan2(float64(rF32(mem, a)), float64(rF32(mem, b)))))
	case ir.OpcodeF32Acos:
		wF32(mem, c, float32(math.Acos(float64(rF32(mem, a)))))
	case ir.OpcodeF32Cos:
		wF32(mem, c, float32(math.Cos(float64(rF32(mem, a)))))
	case ir.OpcodeF32Asin:
		wF32(mem, c, float32(math.Asin(float64(rF32(mem, a)))))
	case ir.OpcodeF32Sin:
		wF32(mem, c, float32(math.Sin(float64(rF32(mem, a)))))
	case ir.OpcodeF32Sqrt:
		wF32(mem, c, float32(math.Sqrt(float64(rF32(mem, a)))))
	case ir.OpcodeF32Log:
		wF32(mem, c, float32(math.Log(float64(rF32(mem, a)))))
	case ir.OpcodeF32Log2:
		wF32(mem, c, float32(math.Log2(float64(rF32(mem, a)))))
	case ir.OpcodeF32Log10:
		wF32(mem, c, float32(math.Log10(float64(rF32(mem, a)))))
	case ir.OpcodeF32Exp:
		wF32(mem, c, float32(math.Exp(float64(rF32(mem, a)))))
	case ir.OpcodeF32Tan:
		wF32(mem, c, float32(math.Tan(float64(rF32(mem, a)))))
	case ir.OpcodeF32Atan:
		wF32(mem, c, float32(math.Atan(float64(rF32(mem, a)))))
	case ir.OpcodeF32Tanh:
		wF32(mem, c, float32(math.Tanh(float64(rF32(mem, a)))))
	case ir.OpcodeF32Floor:
		wF32(mem, c, float32(math.Floor(float64(rF32(mem, a)))))
	case ir.OpcodeF64Isnan:
		wBool(mem, c, math.IsNaN(rF64(mem, a)))
	case ir.OpcodeF64Pow:
		wF64(mem, c, math.Pow(rF64(mem, a), rF64(mem, b)))
	case ir.OpcodeF64Atan2:
		wF64(mem, c, math.Atan2(rF64(mem, a), rF64(mem, b)))
	case ir.OpcodeF64Acos:
		wF64(mem, c, math.Acos(rF64(mem, a)))
	case ir.OpcodeF64Cos:
		wF64(mem, c, math.Cos(rF64(mem, a)))
	case ir.OpcodeF64Asin:
		wF64(mem, c, math.Asin(rF64(mem, a)))
	case ir.OpcodeF64Sin:
		wF64(mem, c, math.Sin(rF64(mem, a)))
	case ir.OpcodeF64Sqrt:
		wF64(mem, c, math.Sqrt(rF64(mem, a)))
	case ir.OpcodeF64Log:
		wF64(mem, c, math.Log(rF64(mem, a)))
	case ir.OpcodeF64Log2:
		wF64(mem, c, math.Log2(rF64(mem, a)))
	case ir.OpcodeF64Log10:
		wF64(mem, c, math.Log10(rF64(mem, a)))
	case ir.OpcodeF64Exp:
		wF64(mem, c, math.Exp(rF64(mem, a)))
	case ir.OpcodeF64Tan:
		wF64(mem, c, math.Tan(rF64(mem, a)))
	case ir.OpcodeF64Atan:
		wF64(mem, c, math.Atan(rF64(mem, a)))
	case ir.OpcodeF64Tanh:
		wF64(mem, c, math.Tanh(rF64(mem, a)))
	case ir.OpcodeF64Floor:
		wF64(mem, c, math.Floor(rF64(mem, a)))
	default:
		if ir.OpcodeCxir(in.InstrOpcode) {
			cxirOpcodeRun(in.InstrOpcode, mem, machine.MachineStackPointer, machine.MachineImageStore, machine.MachineImage)
			return stopSlow
		}
		if ir.OpcodeCompiler(in.InstrOpcode) && machine.MachineCompiler != nil {
			previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeImageCompile)
			machine.MachineCompiler(in.InstrOpcode, mem, machine.MachineStackPointer, in.InstrAux, machine.MachineImageStore)
			machine.MachineRunState.CxRunStateCodeSet(previous)
			return stopSlow
		}
		machine.machineResumePc = machine.MachinePc
		return StopOpcodeInvalid
	}
	return stopSlow
}

// printBytes writes src to the output, from machinePrintCursor on. When the
// output fills up first it keeps the cursor and stops with StopOutputFull at
// the same instruction, which runs again after the caller drains the output.
func (machine *Machine) printBytes(src []byte, mode ir.PrintStrMode) Stop {
	out := machine.MachineOutput
	cursor := int(machine.machinePrintCursor)
	for cursor < len(src) {
		if len(out) == cap(out) {
			return machine.printFull(out, cursor)
		}
		n := copy(out[len(out):cap(out)], src[cursor:])
		out = out[:len(out)+n]
		cursor += n
	}
	if mode == ir.PrintStrModeLine {
		if len(out) == cap(out) {
			return machine.printFull(out, cursor)
		}
		out = append(out, '\n')
	}
	machine.MachineOutput = out
	machine.machinePrintCursor = 0
	return stopSlow
}

// printFull saves a print that did not fit, to go on at cursor.
func (machine *Machine) printFull(out []byte, cursor int) Stop {
	machine.MachineOutput = out
	machine.machinePrintCursor = uint32(cursor)
	machine.machineResumePc = machine.MachinePc
	return StopOutputFull
}

// printValue appends the value of type typ at a in the printf verb, as
// buildString in t4-cx-runtime-opcodes formats it. The lowering only emits the verb and
// type pairs handled here.
func printValue(out []byte, mem []byte, a uint32, typ valuetypes.Code, verb byte) []byte {
	switch typ {
	case valuetypes.BOOL:
		return strconv.AppendBool(out, rBool(mem, a))
	case valuetypes.I8:
		return strconv.AppendInt(out, int64(rI8(mem, a)), 10)
	case valuetypes.I16:
		return strconv.AppendInt(out, int64(rI16(mem, a)), 10)
	case valuetypes.I32:
		return strconv.AppendInt(out, int64(rI32(mem, a)), 10)
	case valuetypes.I64:
		return strconv.AppendInt(out, rI64(mem, a), 10)
	case valuetypes.UI8:
		return strconv.AppendUint(out, uint64(rUI8(mem, a)), 10)
	case valuetypes.UI16:
		return strconv.AppendUint(out, uint64(rUI16(mem, a)), 10)
	case valuetypes.UI32:
		return strconv.AppendUint(out, uint64(rUI32(mem, a)), 10)
	case valuetypes.UI64:
		return strconv.AppendUint(out, rUI64(mem, a), 10)
	case valuetypes.F32:
		if verb == 'f' {
			return strconv.AppendFloat(out, float64(rF32(mem, a)), 'f', 7, 32)
		}
		return strconv.AppendFloat(out, float64(rF32(mem, a)), 'g', -1, 32)
	case valuetypes.F64:
		if verb == 'f' {
			return strconv.AppendFloat(out, rF64(mem, a), 'f', 16, 64)
		}
		return strconv.AppendFloat(out, rF64(mem, a), 'g', -1, 64)
	}
	return out
}

// address returns base plus offset when sizeBytes bytes from there are inside
// the stack and data segment or the heap.
func (machine *Machine) address(base uint32, offset uint32, sizeBytes uint32) (uint32, bool) {
	address := uint64(base) + uint64(offset)
	if address+uint64(sizeBytes) > uint64(machine.machineHeapEnd) {
		return 0, false
	}
	return uint32(address), true
}

// slowStop ends a slow instruction with a stop at that instruction.
func (machine *Machine) slowStop(stop Stop) Stop {
	machine.machineResumePc = machine.MachinePc
	return stop
}

// pointerAddress returns the address a dereference of pointer reads. A
// pointer to a heap object points to its header, so the value starts
// ObjectHeaderSizeBytes on, as DereferencePointerCalculate adds. A pointer
// past the heap is not valid.
func (machine *Machine) pointerAddress(pointer uint64) (uint32, bool) {
	if pointer >= uint64(machine.machineHeapEnd) {
		return 0, false
	}
	if pointer >= uint64(machine.machineDataEnd) {
		pointer += uint64(valuetypes.ObjectHeaderSizeBytes)
	}
	return uint32(pointer), true
}
