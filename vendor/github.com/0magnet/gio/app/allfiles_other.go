// SPDX-License-Identifier: Unlicense OR MIT

//go:build !android

package app

func allFilesAccess() bool { return true }

func allFilesAccessRequest() error { return nil }
