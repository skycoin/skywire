//go:build tinygo || mobile

// Package chatpage pkg/skychat/chatpage/scan_qr_absent.go c4-app-chat
package chatpage

// QRDecode is not built under TinyGo, where it is untested, nor in the mobile library,
// where it exceeds the size budget (Makefile android-mobile-check).
func QRDecode([]byte) (string, error) { return "", errQRUnsupported }
