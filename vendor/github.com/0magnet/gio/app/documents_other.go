// SPDX-License-Identifier: Unlicense OR MIT

//go:build !android

package app

func documentsRootsChanged() {}

func documentsChildrenChanged(string) {}
