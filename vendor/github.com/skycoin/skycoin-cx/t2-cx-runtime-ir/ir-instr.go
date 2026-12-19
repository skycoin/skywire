package ir

// Instr is one instruction, a fixed 32 byte record. A, B and C are operand
// byte offsets, D is a fourth operand for natives with more inputs. N and M
// are immediates, a size, a jump target or a function id. Aux indexes a side
// table. The meaning of each field per opcode is in the Opcode list.
type Instr struct {
	InstrOpcode Opcode
	InstrMode   InstrMode
	InstrA      uint32
	InstrB      uint32
	InstrC      uint32
	InstrD      uint32
	InstrN      uint32
	InstrM      uint32
	InstrAux    uint32
}
