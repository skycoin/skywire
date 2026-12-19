package llvm

// SymbolName is the name of an LLVM global symbol without its @, a runtime
// function such as cx_rt_net_read or an intrinsic such as llvm.memcpy.
type SymbolName string
