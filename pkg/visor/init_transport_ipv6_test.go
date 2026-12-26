// Tests for the v6-forced AR HTTP client. They check only the constructor, since there is no
// v6 fixture and the real dial is tested live.
package visor

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestNewV6ForcedHTTPClient_BuildsNonNil verifies the client has a non-nil Transport.
func TestNewV6ForcedHTTPClient_BuildsNonNil(t *testing.T) {
	c := newV6ForcedHTTPClient()
	if c == nil {
		t.Fatal("newV6ForcedHTTPClient returned nil")
	}
	assert.NotNil(t, c.Transport, "Transport must be set so DialContext is honored")
	assert.NotZero(t, c.Timeout, "Timeout must be set so a hung v6 dial doesn't pin the bind goroutine forever")
}

// TestNewV6ForcedHTTPClient_DialContextWired verifies DialContext is set, since a nil one
// would silently skip the v6 force. It does not touch the network.
func TestNewV6ForcedHTTPClient_DialContextWired(t *testing.T) {
	c := newV6ForcedHTTPClient()
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", c.Transport)
	}
	assert.NotNil(t, tr.DialContext, "DialContext must be set so 'tcp6' force is honored on every dial")

	// A canceled ctx returns at once, so no real network call is made.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tr.DialContext(ctx, "tcp", "127.0.0.1:1")
	if err == nil {
		t.Fatal("expected pre-canceled DialContext to error, got nil")
	}
}
