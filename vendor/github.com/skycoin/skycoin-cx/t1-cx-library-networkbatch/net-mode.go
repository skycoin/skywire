package networkbatch

// NetMode says where the batches come from.
type NetMode int

const (
	// NetModeLive reads sockets.
	NetModeLive NetMode = iota
	// NetModeRecord reads sockets and writes every batch to the replay
	// record.
	NetModeRecord
	// NetModeReplay reads the batches from the replay record and opens no
	// socket.
	NetModeReplay
)
