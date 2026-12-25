package receiver

import (
	"io/fs"
	"os"

	"github.com/0magnet/rsync/internal/filter"
	"github.com/0magnet/rsync/internal/log"
	"github.com/0magnet/rsync/internal/progress"
	"github.com/0magnet/rsync/internal/rsyncopts"
	"github.com/0magnet/rsync/internal/rsyncos"
	"github.com/0magnet/rsync/internal/rsyncwire"
)

// TransferOpts is a subset of Opts which is required for implementing a receiver.
type TransferOpts struct {
	Verbose  bool
	DryRun   bool
	Server   bool
	Progress bool

	DeleteMode        bool
	UpdateOnly        bool
	PreserveGid       bool
	PreserveUid       bool
	PreserveLinks     bool
	PreservePerms     bool
	PreserveDevices   bool
	PreserveSpecials  bool
	PreserveTimes     bool
	PreserveHardlinks bool
	IgnoreTimes       bool
	AlwaysChecksum    bool
	DoFsync           bool
	KeepPartial       bool
	SparseFiles       bool

	InfoGTE  func(rsyncopts.InfoLevel, uint16) bool
	DebugGTE func(rsyncopts.DebugLevel, uint16) bool
}

type Transfer struct {
	// config
	Logger   log.Logger
	Opts     *TransferOpts
	Dest     string
	DestRoot *os.Root
	Env      *rsyncos.Env
	// PermsOnly leaves out the setuid, setgid and sticky bits of the sender.
	PermsOnly bool
	Progress  progress.Printer
	// Filter keeps what it excludes from being deleted. It may be nil.
	Filter *filter.List

	// state
	Conn         *rsyncwire.Conn
	Seed         int32
	IOErrors     int32
	Users        map[int32]mapping
	Groups       map[int32]mapping
	defaultPerms fs.FileMode
	retouchDirs  []retouchDir
	skipped      int // items that something in the way kept out
}

type retouchDir struct {
	f    *File
	perm fs.FileMode
}

func (rt *Transfer) listOnly() bool { return rt.Dest == "" }
