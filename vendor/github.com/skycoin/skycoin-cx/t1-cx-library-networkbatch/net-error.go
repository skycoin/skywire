package networkbatch

// NetError is the detail of a NetTriggerError entry. The numbers are part of
// the language, net.ErrorRefused and so on.
type NetError int32

const (
	NetErrorNone NetError = iota
	// NetErrorOther is any error without its own number.
	NetErrorOther
	// NetErrorRefused is a dial the peer refused.
	NetErrorRefused
	// NetErrorReset is a connection the peer reset.
	NetErrorReset
	// NetErrorTimeout is a dial that did not connect in time.
	NetErrorTimeout
	// NetErrorAddress is an address that does not parse or resolve.
	NetErrorAddress
	// NetErrorAddressInUse is a listen on an address in use.
	NetErrorAddressInUse
	// NetErrorSocketTableFull is an accepted connection that found no free
	// socket index. It is closed.
	NetErrorSocketTableFull
	// NetErrorCount is one past the last error.
	NetErrorCount
)
