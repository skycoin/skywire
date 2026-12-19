package networkbatch

// netSocketKind is what a socket index holds.
type netSocketKind uint8

const (
	netSocketKindNone netSocketKind = iota
	netSocketKindTCPListener
	netSocketKindTCPStream
	netSocketKindUDP
)
