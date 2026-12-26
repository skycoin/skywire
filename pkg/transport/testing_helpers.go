// Package transport pkg/transport/testing_helpers.go c2-net-transport
package transport

import (
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// CloseForTest marks mt closed without the full close(), which needs a discovery client.
func (mt *ManagedTransport) CloseForTest() { mt.markDone() }

// InjectTransportForTest adds mt to the manager without dialing, for tests only.
func (tm *Manager) InjectTransportForTest(mt *ManagedTransport) {
	tm.mx.Lock()
	defer tm.mx.Unlock()
	tm.tps[mt.Entry.ID] = mt
	tm.track(mt)
}

// NewManagedTransportForTest creates a minimal ManagedTransport with a no-op queueDeletion to
// avoid a nil pointer on close.
func NewManagedTransportForTest(conn network.Transport) *ManagedTransport {
	return &ManagedTransport{
		log:           logging.MustGetLogger("tp:test"),
		transport:     conn,
		transportCh:   make(chan struct{}, 1),
		done:          make(chan struct{}),
		queueDeletion: func(_ uuid.UUID) {}, // no-op for tests
		LogEntry:      NewLogEntry(),        // so logSent/logRecv don't nil-deref
	}
}
