//go:build !windows

// Package vpn pkg/vpn/client_rights_other.go c3-app-vpn
package vpn

func clientRightsCheck() error { return nil }
