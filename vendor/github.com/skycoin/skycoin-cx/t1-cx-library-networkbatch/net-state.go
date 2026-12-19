package networkbatch

import (
	"sync"
	"time"
)

// NetState is the whole net runtime. One exists per process.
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

	netTimers NetTimerWheel
	netPeers  NetPeerTable

	netRecord netRecordWriter
	netReplay netReplay

	// NetUpdateWork counts the entries and sockets each update touched, for
	// the test that the work grows with the ready count and not with the
	// socket count.
	NetUpdateWork int64
}
