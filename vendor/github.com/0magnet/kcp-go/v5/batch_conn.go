package kcp

import "golang.org/x/net/ipv4"

// batchPacketConn has the methods of xlib-go batch.Conn. Declaring it here
// keeps sess.go from importing the batch package on targets that cannot use it.
type batchPacketConn interface {
	ReadBatch(ms []ipv4.Message, flags int) (int, error)
	WriteBatch(ms []ipv4.Message, flags int) (int, error)
}
