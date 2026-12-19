// SPDX-License-Identifier: Unlicense OR MIT

//go:build !android

package app

func permissionGranted(string) bool { return true }

func permissionRequest(_ string, done func(bool)) error {
	go done(true)
	return nil
}
