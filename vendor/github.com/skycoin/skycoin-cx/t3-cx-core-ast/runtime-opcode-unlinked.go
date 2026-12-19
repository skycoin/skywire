package ast

// RuntimeOpcodeUnlinked is the panic value of an opcode the binary does not
// link. cx and a cx build core refuse such a program before it runs.
type RuntimeOpcodeUnlinked int
