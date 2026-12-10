package visor

import (
	"sync"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestOverviewListsEachConnectedHypervisorOnce(t *testing.T) {
	hvPK, _ := cipher.GenerateKeyPair()
	v := &Visor{
		conf:                 &visorconfig.V1{Common: &visorconfig.Common{}, Hypervisors: []cipher.PubKey{hvPK}},
		connectedHypervisors: map[cipher.PubKey]bool{hvPK: true},
		initLock:             new(sync.RWMutex),
	}
	linkServing(v, hvPK)
	overview, err := v.Overview()
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.ConnectedHypervisor) != 1 || overview.ConnectedHypervisor[0] != hvPK {
		t.Fatalf("ConnectedHypervisor = %v, want [%v]", overview.ConnectedHypervisor, hvPK)
	}
}
