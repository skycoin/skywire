package dmsg

import (
	"testing"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// TestPickCarrier checks that the first advertised listed carrier wins, else QUIC then TCP,
// and that an explicit tcp beats QUIC.
func TestPickCarrier(t *testing.T) {
	full := &disc.Entry{
		Protocol: "quic",
		Server: &disc.Server{
			Address:    "1.2.3.4:8081",
			AddressWS:  "ws://1.2.3.4:8083/dmsg",
			AddressWT:  "https://1.2.3.4:8084/dmsg",
			AddressUDP: "1.2.3.4:8085",
		},
	}
	tcpOnly := &disc.Entry{Server: &disc.Server{Address: "1.2.3.4:8081"}}

	cases := []struct {
		name     string
		carriers []string
		entry    *disc.Entry
		wantNet  string
		wantAddr string
	}{
		{"empty defaults to quic when advertised", nil, full, "quic", "1.2.3.4:8085"},
		{"empty falls to tcp without quic", nil, tcpOnly, "tcp", "1.2.3.4:8081"},
		{"ws preferred", []string{"ws"}, full, "ws", "ws://1.2.3.4:8083/dmsg"},
		{"wt preferred", []string{"wt"}, full, "wt", "https://1.2.3.4:8084/dmsg"},
		{"explicit tcp beats advertised quic", []string{"tcp"}, full, "tcp", "1.2.3.4:8081"},
		{"first advertised wins (wt before ws)", []string{"wt", "ws"}, full, "wt", "https://1.2.3.4:8084/dmsg"},
		// A non-empty carrier list is a capability set, so no match gives "" rather than a TCP
		// fallback. Only an empty list falls back to QUIC then TCP.
		{"ws/wt-only client can't reach a tcp-only server", []string{"wt", "ws"}, tcpOnly, "", ""},
		{"non-empty list without a dialable default → none", []string{"bogus"}, full, "", ""},
		{"ws-only client, server advertises no ws → none", []string{"ws"}, tcpOnly, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotNet, gotAddr := pickCarrier(c.carriers, c.entry)
			if gotNet != c.wantNet || gotAddr != c.wantAddr {
				t.Fatalf("pickCarrier(%v) = (%q,%q), want (%q,%q)", c.carriers, gotNet, gotAddr, c.wantNet, c.wantAddr)
			}
		})
	}
}

// TestProtocolLabel checks that WebSocket reports wss or ws by scheme and an accepted
// session reports "accepted".
func TestProtocolLabel(t *testing.T) {
	cases := []struct {
		carrier string
		addr    string
		want    string
	}{
		{CarrierTCP, "1.2.3.4:8081", "tcp"},
		{CarrierWS, "ws://1.2.3.4:8083/dmsg", "ws"},
		{CarrierWS, "wss://dmsg.example.com/dmsg", "wss"},
		{CarrierWS, "https://dmsg.example.com/dmsg", "wss"},
		{CarrierWS, "WSS://UPPER.example.com/dmsg", "wss"},
		{CarrierWT, "https://1.2.3.4:8084/dmsg", "webtransport"},
		{CarrierQUIC, "1.2.3.4:8085", "quic"},
		{"", "", "accepted"},
	}
	for _, c := range cases {
		if got := ProtocolLabel(c.carrier, c.addr); got != c.want {
			t.Fatalf("ProtocolLabel(%q,%q) = %q, want %q", c.carrier, c.addr, got, c.want)
		}
	}
}
