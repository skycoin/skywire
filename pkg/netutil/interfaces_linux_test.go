//go:build linux && !android

package netutil

import (
	"net"
	"slices"
	"testing"
)

// TestAddrDumpMatchesNet checks the Android path against the standard library
// on this host: every interface holding an address, with the same name, MTU,
// flags and addresses.
func TestAddrDumpMatchesNet(t *testing.T) {
	msgs, err := addrDump()
	if err != nil {
		t.Fatalf("addrDump: %v", err)
	}
	got := interfacesFromAddrDump(msgs)
	if len(got) == 0 {
		t.Fatal("no interfaces from the address dump")
	}
	want, err := net.Interfaces()
	if err != nil {
		t.Fatalf("net.Interfaces: %v", err)
	}
	for _, ifi := range got {
		i := slices.IndexFunc(want, func(w net.Interface) bool { return w.Index == ifi.Index })
		if i < 0 {
			t.Errorf("interface %d %s not in net.Interfaces", ifi.Index, ifi.Name)
			continue
		}
		w := want[i]
		if ifi.Name != w.Name || ifi.MTU != w.MTU || ifi.Flags != w.Flags {
			t.Errorf("interface %d = {%s %d %v}, want {%s %d %v}",
				ifi.Index, ifi.Name, ifi.MTU, ifi.Flags, w.Name, w.MTU, w.Flags)
		}
		wantAddrs, err := w.Addrs()
		if err != nil {
			t.Fatalf("Addrs(%s): %v", w.Name, err)
		}
		gotAddrs := addrsFromAddrDump(msgs, ifi.Index)
		if !slices.Equal(addrStrings(gotAddrs), addrStrings(wantAddrs)) {
			t.Errorf("%s addresses = %v, want %v", ifi.Name, gotAddrs, wantAddrs)
		}
	}
}

func addrStrings(addrs []net.Addr) []string {
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.String())
	}
	slices.Sort(out)
	return out
}
