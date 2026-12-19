//go:build tinygo

// Package chatpage pkg/skychat/chatpage/scan_qr_tinygo.go c4-app-chat
package chatpage

// QRDecode is not built under TinyGo, where the decoder is untested.
func QRDecode([]byte) (string, error) { return "", errQRUnsupported }
