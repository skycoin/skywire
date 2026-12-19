package llvm

type pendingCall struct {
	pendingCallActive bool
	pendingCallFrame  uint32
	pendingCallArgs   map[uint32]llvmValueText
	pendingCallSizes  map[uint32]uint32
}
