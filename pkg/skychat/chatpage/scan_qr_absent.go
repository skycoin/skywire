//go:build tinygo || mobile

// Package chatpage pkg/skychat/chatpage/scan_qr_absent.go c4-app-chat
package chatpage

// QRDecode is not built under TinyGo, where the decoder is untested, nor in
// the mobile library, whose Android app lends the page its own decoder and
// whose size budget the decoder exceeds (Makefile android-mobile-check).
func QRDecode([]byte) (string, error) { return "", errQRUnsupported }
