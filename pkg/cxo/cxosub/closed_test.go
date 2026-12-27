// Package cxosub pkg/cxo/cxosub/closed_test.go c2-net-cxo
package cxosub

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAcquireAfterCloseStartsNothing(t *testing.T) {
	m := NewManager(Deps{}, time.Minute)
	m.Close()
	for tab := range tabFeedDeps {
		m.AcquireFor(tab)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	require.Empty(t, m.feeds)
}
