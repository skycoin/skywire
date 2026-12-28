package deskhost

import (
	"testing"

	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
)

func TestSettingRowsDesk(t *testing.T) {
	rows := settingRows(autoconfigcmd.SkyenvState{Flags: autoconfigcmd.Describe()})
	locked := map[string]bool{}
	for _, r := range rows {
		locked[r.Key] = r.Locked
	}
	if !locked["ISHYPERVISOR"] || locked["MINDMSGSESS"] {
		t.Fatalf("locked = %v", locked)
	}
	if !hostOnly("VPNROUTERSSID") || hostOnly("MINDMSGSESS") {
		t.Fatal("hostOnly")
	}
}
