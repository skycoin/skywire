package receiver

import (
	"io/fs"
	"os"
)

// chmodBits are what chmod sets.
//
// rsync/rsync.h:CHMOD_BITS
const chmodBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

// rsync/rsync.c:dest_mode
func (rt *Transfer) destPerm(f *File, st os.FileInfo) fs.FileMode {
	senderPerm := fs.FileMode(f.Mode).Perm()
	if rt.Opts.PreservePerms { // --perms means apply the sender permissions
		if rt.PermsOnly {
			return senderPerm
		}
		return senderPerm | specialBits(f.Mode)
	}
	if st != nil {
		return st.Mode() & chmodBits // keep existing permissions
	}
	return senderPerm & rt.defaultPerms
}

func specialBits(mode int32) fs.FileMode {
	var bits fs.FileMode
	if mode&0o4000 != 0 {
		bits |= fs.ModeSetuid
	}
	if mode&0o2000 != 0 {
		bits |= fs.ModeSetgid
	}
	if mode&0o1000 != 0 {
		bits |= fs.ModeSticky
	}
	return bits
}
