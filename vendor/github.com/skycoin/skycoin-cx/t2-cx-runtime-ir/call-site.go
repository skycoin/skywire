package ir

// CallSite is one OpcodeCall instruction, at CallSitePc of CallSiteCaller,
// that calls CallSiteCallee.
type CallSite struct {
	CallSiteCaller uint32
	CallSitePc     uint32
	CallSiteCallee uint32
}
