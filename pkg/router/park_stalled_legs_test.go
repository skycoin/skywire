package router

import "testing"

// TestParkStalledLegs checks adaptive mode parks rather than removes under a stuck frontier,
// and parks nothing when the frontier is healthy.
func TestParkStalledLegs(t *testing.T) {
	cases := []struct {
		name             string
		manual, gapStuck bool
		want             legStallAction
	}{
		{"adaptive + stuck frontier → PARK (avoid orphaning in-flight)", false, true, legStallPark},
		{"manual + stuck frontier → park", true, true, legStallPark},
		{"manual + healthy frontier → IGNORE (idle is not stalled)", true, false, legStallIgnore},
		{"adaptive + healthy frontier → REMOVE (genuine black-hole)", false, false, legStallRemove},
	}
	for _, c := range cases {
		if got := stalledLegAction(c.manual, c.gapStuck); got != c.want {
			t.Errorf("%s: stalledLegAction(manual=%v,gapStuck=%v)=%v, want %v",
				c.name, c.manual, c.gapStuck, got, c.want)
		}
	}
}
