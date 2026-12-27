package skyobject

import (
	"testing"
)

// TestNewConfigPopulatesMaxFillingParallel checks that NewConfig sets
// MaxFillingParallel and does not leave it zero.
func TestNewConfigPopulatesMaxFillingParallel(t *testing.T) {
	c := NewConfig()
	if c.MaxFillingParallel != MaxFillingParallel {
		t.Fatalf("NewConfig().MaxFillingParallel = %d, want %d (the documented constant)",
			c.MaxFillingParallel, MaxFillingParallel)
	}
	if c.MaxFillingParallel <= 0 {
		t.Fatalf("NewConfig().MaxFillingParallel must be > 0 to avoid the 1024 fallback in node/head.go, got %d",
			c.MaxFillingParallel)
	}
}
