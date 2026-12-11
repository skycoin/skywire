package ast

// CompileErrorOperands are the operands of a compile error, each a
// stringpool.StringGid or an integer as the format of its code says.
type CompileErrorOperands [4]int64
