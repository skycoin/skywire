package sender

import (
	"io"

	"github.com/0magnet/rsync/internal/log"
	"github.com/0magnet/rsync/internal/progress"
	"github.com/0magnet/rsync/internal/rsyncopts"
	"github.com/0magnet/rsync/internal/rsyncos"
	"github.com/0magnet/rsync/internal/rsyncwire"
)

type Osenv struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// TransferOpts is a subset of Opts which is required for implementing a receiver.
type TransferOpts struct {
	Verbose bool
	DryRun  bool

	DeleteMode        bool
	PreserveGid       bool
	PreserveUid       bool
	PreserveLinks     bool
	PreservePerms     bool
	PreserveDevices   bool
	PreserveSpecials  bool
	PreserveTimes     bool
	PreserveHardlinks bool
}

type Transfer struct {
	// config
	// Opts *Opts
	Logger   log.Logger
	Opts     *rsyncopts.Options
	Env      *rsyncos.Env
	Progress progress.Printer
	Source   FileSource // for modules specifying a fs.FS

	// state
	Conn      *rsyncwire.Conn
	Seed      int32
	lastMatch int64
	unread    int // files and folders that could not be read
}

//func (rt *Transfer) listOnly() bool { return rt.Dest == "" }
