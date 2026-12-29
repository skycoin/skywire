// VIOLATION HOST-052: N, the sockets, the timer and the channel of the host in the state of the core. It moves to
// cx-host.

package networkbatch

import (
	"sync"
	"time"
)

// NetState is the net runtime of one program run, see NetRunStart.
type NetState struct {
	netMutex sync.Mutex
	netMode  NetMode

	netSockets  [NetSocketCountMax]*netSocket
	netArrivals chan netArrival
	// netLocal are events the program side posts itself, a listen or UDP
	// dial result, which must not wait on the channel it drains.
	netLocal      [NetSocketCountMax]netArrival
	netLocalCount int

	netBatch      [NetBatchCountMax]NetEntry
	netBatchCount int
	netBatchNext  int

	netTouched      [NetBatchCountMax]*netSocket
	netTouchedCount int
	netDroppedList  [NetSocketCountMax]*netSocket
	netDroppedCount int
	netSendList     [NetSocketCountMax]int32
	netSendCount    int

	netClockStart        time.Time
	netClockMilliseconds int64
	netUpdateCount       int64
	netWaitTimer         *time.Timer
	// netStop is closed when the host stops the program, see NetStopRequest.
	netStop     chan struct{}
	netStopOnce sync.Once

	netTimers NetTimerWheel
	netPeers  NetPeerTable

	netRecord netRecordWriter
	netReplay netReplay

	// NetUpdateWork counts the entries and sockets each update touched, for
	// the test that the work grows with the ready count and not with the
	// socket count.
	NetUpdateWork int64
}
