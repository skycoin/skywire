package llvm

// OpcodeTemplateText is the inline LLVM IR of a scalar opcode with its
// placeholders, such as {r} = add {T} {a}, {b}.
type OpcodeTemplateText string
