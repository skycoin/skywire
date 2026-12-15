//go:build linux && !android

// Package netutil pkg/netutil/interfaces_linux.go c0-com-util
package netutil

import (
	"net"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/skycoin/skywire/pkg/androidenv"
)

// A linux build run on Android, as in Termux, meets the same netlink denial
// that anet works around for GOOS=android, but anet only applies its fix in
// android builds. So this file does what anet does: one RTM_GETADDR dump,
// which Android allows, and ioctls for each interface's name, MTU and flags.

// Interfaces lists the network interfaces.
func Interfaces() ([]net.Interface, error) {
	if !androidenv.Detected() {
		return net.Interfaces()
	}
	msgs, err := addrDump()
	if err != nil {
		return nil, &net.OpError{Op: "route", Net: "ip+net", Err: err}
	}
	return interfacesFromAddrDump(msgs), nil
}

// InterfaceAddrs lists the addresses of one interface.
func InterfaceAddrs(ifi *net.Interface) ([]net.Addr, error) {
	if !androidenv.Detected() {
		return ifi.Addrs()
	}
	msgs, err := addrDump()
	if err != nil {
		return nil, &net.OpError{Op: "route", Net: "ip+net", Err: err}
	}
	return addrsFromAddrDump(msgs, ifi.Index), nil
}

// addrDump asks the kernel for every interface address. Unlike
// syscall.NetlinkRIB it does not bind the socket, which Android refuses.
func addrDump() ([]syscall.NetlinkMessage, error) {
	s, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_ROUTE)
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	defer syscall.Close(s) //nolint:errcheck

	const seq = 1
	req := make([]byte, syscall.NLMSG_HDRLEN+syscall.SizeofRtGenmsg)
	hdr := (*syscall.NlMsghdr)(unsafe.Pointer(&req[0])) //nolint:gosec // the netlink wire header
	hdr.Len = uint32(len(req))                          //nolint:gosec // 20 bytes
	hdr.Type = syscall.RTM_GETADDR
	hdr.Flags = syscall.NLM_F_DUMP | syscall.NLM_F_REQUEST
	hdr.Seq = seq
	req[syscall.NLMSG_HDRLEN] = syscall.AF_UNSPEC
	if err := syscall.Sendto(s, req, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return nil, os.NewSyscallError("sendto", err)
	}
	local, err := syscall.Getsockname(s)
	if err != nil {
		return nil, os.NewSyscallError("getsockname", err)
	}
	localNL, ok := local.(*syscall.SockaddrNetlink)
	if !ok {
		return nil, syscall.EINVAL
	}

	var all []syscall.NetlinkMessage
	buf := make([]byte, os.Getpagesize())
	for {
		n, _, err := syscall.Recvfrom(s, buf, 0)
		if err != nil {
			return nil, os.NewSyscallError("recvfrom", err)
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return nil, os.NewSyscallError("parsenetlinkmessage", err)
		}
		for _, m := range msgs {
			if m.Header.Seq != seq || m.Header.Pid != localNL.Pid {
				return nil, syscall.EINVAL
			}
			switch m.Header.Type {
			case syscall.NLMSG_DONE:
				return all, nil
			case syscall.NLMSG_ERROR:
				return nil, syscall.EINVAL
			}
			// Copy out of buf, which the next Recvfrom overwrites.
			m.Data = append([]byte(nil), m.Data...)
			all = append(all, m)
		}
	}
}

// interfacesFromAddrDump lists each interface that holds an address once,
// in dump order. An interface with no address is missing, as with anet.
func interfacesFromAddrDump(msgs []syscall.NetlinkMessage) []net.Interface {
	var ift []net.Interface
	seen := map[uint32]bool{}
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWADDR || len(m.Data) < syscall.SizeofIfAddrmsg {
			continue
		}
		ifam := (*syscall.IfAddrmsg)(unsafe.Pointer(&m.Data[0])) //nolint:gosec // length checked above
		if seen[ifam.Index] {
			continue
		}
		seen[ifam.Index] = true
		if ifi, err := interfaceByIoctl(ifam.Index); err == nil {
			ift = append(ift, ifi)
		}
	}
	return ift
}

// addrsFromAddrDump lists the addresses of interface index.
func addrsFromAddrDump(msgs []syscall.NetlinkMessage, index int) []net.Addr {
	var addrs []net.Addr
	for i := range msgs {
		m := &msgs[i]
		if m.Header.Type != syscall.RTM_NEWADDR || len(m.Data) < syscall.SizeofIfAddrmsg {
			continue
		}
		ifam := (*syscall.IfAddrmsg)(unsafe.Pointer(&m.Data[0])) //nolint:gosec // length checked above
		if int(ifam.Index) != index {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(m)
		if err != nil {
			continue
		}
		if a := addrFromAttrs(ifam, attrs); a != nil {
			addrs = append(addrs, a)
		}
	}
	return addrs
}

// addrFromAttrs follows net's newAddr in interface_linux.go: on a
// point-to-point link IFA_LOCAL is the local address and IFA_ADDRESS the peer.
func addrFromAttrs(ifam *syscall.IfAddrmsg, attrs []syscall.NetlinkRouteAttr) net.Addr {
	pointToPoint := false
	for _, a := range attrs {
		if a.Attr.Type == syscall.IFA_LOCAL {
			pointToPoint = true
			break
		}
	}
	for _, a := range attrs {
		if pointToPoint && a.Attr.Type == syscall.IFA_ADDRESS {
			continue
		}
		switch {
		case ifam.Family == syscall.AF_INET && len(a.Value) >= net.IPv4len:
			return &net.IPNet{
				IP:   net.IPv4(a.Value[0], a.Value[1], a.Value[2], a.Value[3]),
				Mask: net.CIDRMask(int(ifam.Prefixlen), 8*net.IPv4len),
			}
		case ifam.Family == syscall.AF_INET6 && len(a.Value) >= net.IPv6len:
			ip := make(net.IP, net.IPv6len)
			copy(ip, a.Value)
			return &net.IPNet{IP: ip, Mask: net.CIDRMask(int(ifam.Prefixlen), 8*net.IPv6len)}
		}
	}
	return nil
}

func interfaceByIoctl(index uint32) (net.Interface, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return net.Interface{}, err
	}
	defer unix.Close(fd) //nolint:errcheck

	ifr, err := unix.NewIfreq("")
	if err != nil {
		return net.Interface{}, err
	}
	ifr.SetUint32(index)
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFNAME, ifr); err != nil {
		return net.Interface{}, err
	}
	ifi := net.Interface{Index: int(index), Name: ifr.Name()}

	if ifr, err = unix.NewIfreq(ifi.Name); err != nil {
		return net.Interface{}, err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFMTU, ifr); err != nil {
		return net.Interface{}, err
	}
	ifi.MTU = int(int32(ifr.Uint32())) //nolint:gosec // the kernel's int

	if ifr, err = unix.NewIfreq(ifi.Name); err != nil {
		return net.Interface{}, err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return net.Interface{}, err
	}
	ifi.Flags = flagsFromKernel(ifr.Uint16())
	return ifi, nil
}

func flagsFromKernel(raw uint16) net.Flags {
	var f net.Flags
	for _, pair := range []struct {
		kernel uint16
		flag   net.Flags
	}{
		{unix.IFF_UP, net.FlagUp},
		{unix.IFF_RUNNING, net.FlagRunning},
		{unix.IFF_BROADCAST, net.FlagBroadcast},
		{unix.IFF_LOOPBACK, net.FlagLoopback},
		{unix.IFF_POINTOPOINT, net.FlagPointToPoint},
		{unix.IFF_MULTICAST, net.FlagMulticast},
	} {
		if raw&pair.kernel != 0 {
			f |= pair.flag
		}
	}
	return f
}
