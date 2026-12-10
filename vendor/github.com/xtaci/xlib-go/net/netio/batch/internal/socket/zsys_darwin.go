package socket

import "github.com/xtaci/xlib-go/net/netio/batch/internal/syscall"

type mmsghdr = syscall.MsghdrX

func recvmsgs(fd uintptr, hs []mmsghdr, flags int) (int, error) {
	return syscall.RecvMsgs(fd, hs, flags)
}

func sendmsgs(fd uintptr, hs []mmsghdr, flags int) (int, error) {
	return syscall.SendMsgs(fd, hs, flags)
}
