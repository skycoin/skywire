package skynet

import (
	"net"
	"os"
	"strings"
	"testing"
)

// TestClientServeLowPortHint checks that a refused bind on a port below 1024
// tells the user to pick a higher local port.
func TestClientServeLowPortHint(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may bind low ports")
	}
	l, err := net.Listen("tcp", "127.0.0.1:1022")
	if err == nil {
		l.Close() //nolint:errcheck,gosec
		t.Skip("this host lets unprivileged users bind low ports")
	}
	c := &Client{localPort: 1022}
	err = c.Serve()
	if err == nil || !strings.Contains(err.Error(), "1024 or above") {
		t.Fatalf("want the low port hint, got %v", err)
	}
}
