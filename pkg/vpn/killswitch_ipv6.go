// Package vpn pkg/vpn/killswitch_ipv6.go c3-app-vpn
package vpn

import (
	"encoding/binary"
	"io"
)

// ipv6Refuser drops the IPv6 packets the killswitch routes into the TUN and tells their
// sender, so programs turn to IPv4 at once. The tunnel carries only IPv4.
type ipv6Refuser struct {
	tun, next io.Writer
}

func (r ipv6Refuser) Write(p []byte) (int, error) {
	if len(p) == 0 || p[0]>>4 != 6 {
		return r.next.Write(p)
	}
	if reply := ipv6RefusalPacket(p); reply != nil {
		_, _ = r.tun.Write(reply) //nolint:errcheck // without it the sender only waits longer
	}
	return len(p), nil
}

const (
	ipv6HeaderLen  = 40
	protocolICMPv6 = 58
	// ipv6MinMTU is the most an ICMPv6 error may fill (RFC 4443, section 2.4 (c)).
	ipv6MinMTU = 1280
)

// ipv6RefusalPacket returns the ICMPv6 "administratively prohibited" answer to packet
// (RFC 4443, section 3.1), or nil when it must not be answered (section 2.4 (e)).
func ipv6RefusalPacket(packet []byte) []byte {
	if len(packet) < ipv6HeaderLen {
		return nil
	}
	src, dst := packet[8:24], packet[24:40]
	unspecified := true
	for _, b := range src {
		unspecified = unspecified && b == 0
	}
	if unspecified || src[0] == 0xff || dst[0] == 0xff || packet[6] == protocolICMPv6 {
		return nil
	}

	const icmpHeaderLen = 8
	quoted := packet[:min(len(packet), ipv6MinMTU-ipv6HeaderLen-icmpHeaderLen)]
	reply := make([]byte, ipv6HeaderLen+icmpHeaderLen, ipv6HeaderLen+icmpHeaderLen+len(quoted))
	reply = append(reply, quoted...)
	icmp := reply[ipv6HeaderLen:]
	reply[0] = 6 << 4
	binary.BigEndian.PutUint16(reply[4:], uint16(len(icmp))) //nolint:gosec // at most ipv6MinMTU
	reply[6], reply[7] = protocolICMPv6, 64
	copy(reply[8:24], dst)
	copy(reply[24:40], src)
	icmp[0], icmp[1] = 1, 1 // destination unreachable, administratively prohibited

	// The checksum covers a pseudo header of both addresses, length and protocol.
	sum := uint32(len(icmp)) + protocolICMPv6 //nolint:gosec // at most ipv6MinMTU
	for _, part := range [][]byte{reply[8:40], icmp} {
		for i, b := range part {
			sum += uint32(b) << (8 * (1 - i%2))
		}
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	binary.BigEndian.PutUint16(icmp[2:], ^uint16(sum)) //nolint:gosec // folded to 16 bits
	return reply
}
