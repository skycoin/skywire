package receiver

import (
	"strconv"

	"github.com/0magnet/rsync"
)

// listedMode returns mode as ls and rsync show it. [io/fs.FileMode] uses
// other letters.
//
// rsync/lib/permstring.c:permstring
func listedMode(mode int32) string {
	kind := byte('-')
	switch mode & rsync.S_IFMT {
	case rsync.S_IFDIR:
		kind = 'd'
	case rsync.S_IFLNK:
		kind = 'l'
	case rsync.S_IFBLK:
		kind = 'b'
	case rsync.S_IFCHR:
		kind = 'c'
	case rsync.S_IFIFO:
		kind = 'p'
	case rsync.S_IFSOCK:
		kind = 's'
	}
	text := []byte("?rwxrwxrwx")
	text[0] = kind
	for i := 0; i < 9; i++ {
		if mode&(1<<i) == 0 {
			text[9-i] = '-'
		}
	}
	for _, special := range []struct {
		bit         int32
		place       int
		with, alone byte
	}{{0o4000, 3, 's', 'S'}, {0o2000, 6, 's', 'S'}, {0o1000, 9, 't', 'T'}} {
		if mode&special.bit == 0 {
			continue
		}
		if text[special.place] == 'x' {
			text[special.place] = special.with
		} else {
			text[special.place] = special.alone
		}
	}
	return string(text)
}

// listedSize separates the thousands of size.
func listedSize(size int64) string {
	text := strconv.FormatInt(size, 10)
	for i := len(text) - 3; i > 0 && text[i-1] != '-'; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}
