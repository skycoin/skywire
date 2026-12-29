package networkbatch

import "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"

// NetSource is where a net run takes its batches from, the sockets when it is
// zero. cx --net-record and --net-replay set it, and CX_NET_REPLAY in a built
// program.
type NetSource struct {
	NetSourceMode       NetMode
	NetSourceRecordFile hostpath.NetReplayRecordFile
}
