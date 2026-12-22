package logstore

import (
	"io"
	"testing"

	"github.com/skycoin/skywire/pkg/logging"
)

// GetLogs may run while lines are written. The race detector is the check.
func TestGetLogsDuringWrites(t *testing.T) {
	master := logging.NewMasterLogger()
	master.SetOutput(io.Discard)
	store, hook := MakeStore(4)
	master.AddHook(hook)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			master.Info("line")
		}
	}()
	for range 200 {
		store.GetLogs()
	}
	<-done
}
