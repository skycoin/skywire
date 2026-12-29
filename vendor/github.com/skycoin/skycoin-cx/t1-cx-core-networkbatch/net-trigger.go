package networkbatch

// NetTrigger says why an entry is in the batch. The numbers are part of the
// language, net.TriggerData and so on.
type NetTrigger int32

const (
	// NetTriggerNone is the entry NetReadyNext returns after the last one.
	NetTriggerNone NetTrigger = iota
	// NetTriggerReceived is a received payload, the CX constant
	// net.TriggerData. The detail is its length.
	NetTriggerReceived
	// NetTriggerAccepted is a connection a TCP listener accepted. The detail
	// is the socket index of the new connection.
	NetTriggerAccepted
	// NetTriggerConnected is a TCP dial that connected, or a UDP dial.
	NetTriggerConnected
	// NetTriggerListening is a listener that is bound. The detail is its
	// port.
	NetTriggerListening
	// NetTriggerClosed is a TCP connection the peer closed.
	NetTriggerClosed
	// NetTriggerError is a failed dial, listen, read or write. The detail is
	// a NetError.
	NetTriggerError
	// NetTriggerTimeout is a timeout NetTimeoutSet started that expired.
	NetTriggerTimeout
	// NetTriggerDropped counts the UDP datagrams dropped since the last
	// dropped entry of the socket, in the detail, because the ring or the
	// channel was full.
	NetTriggerDropped
	// NetTriggerSent says the peer took what a socket set with
	// NetWriteWaitSet was handed, so it can be written to again.
	NetTriggerSent
	// NetTriggerCount is one past the last trigger.
	NetTriggerCount
)
