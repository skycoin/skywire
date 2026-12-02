//go:build !nocxos

package fileopcodes

// The constant codes of the os.* constants. The six codes before the first
// were the os.RUN_* constants, which are the osproc.RUN_* constants of
// osproc_constants.go since 2611290003 (decision D170).
const (
	// os.FileModes (FIXME: these are uint32 in Go, with _DIR & _TYPE exceeding math.MaxInt32)
	//CONST_OS_FILEMODE_DIR
	//CONST_OS_FILEMODE_TYPE
	CONST_OS_FILEMODE_APPEND = iota + 0xFFFF + 6
	CONST_OS_FILEMODE_EXCLUSIVE
	CONST_OS_FILEMODE_TEMPORARY
	CONST_OS_FILEMODE_SYMLINK
	CONST_OS_FILEMODE_DEVICE
	CONST_OS_FILEMODE_NAMED_PIPE
	CONST_OS_FILEMODE_SOCKET
	CONST_OS_FILEMODE_SETUID
	CONST_OS_FILEMODE_SETGID
	CONST_OS_FILEMODE_CHAR_DEVICE
	CONST_OS_FILEMODE_STICKY
	CONST_OS_FILEMODE_IRREGULAR
	CONST_OS_FILEMODE_PERM

	CONST_OS_SEEK_SET
	CONST_OS_SEEK_CUR
	CONST_OS_SEEK_END
)

// ConstantsInit registers the os.* constants through constantAdd,
// actions.ConstI32Add in cx. Taking it as an argument keeps the compiler out
// of this package, so the cx build core can link the file library. It also
// registers the osproc.RUN_* constants.
func ConstantsInit(constantAdd func(code int, name string, value int32)) {
	// os.FileModes (FIXME: these are uint32 in Go, with _DIR & _TYPE exceeding math.MaxInt32)
	//cxcore.ConstI32Add(CONST_OS_FILEMODE_DIR, "os.ModeDir", 2147483648)
	//cxcore.ConstI32Add(CONST_OS_FILEMODE_TYPE, "os.ModeType", 2399666176)
	constantAdd(CONST_OS_FILEMODE_APPEND, "os.ModeAppend", 1073741824)
	constantAdd(CONST_OS_FILEMODE_EXCLUSIVE, "os.ModeExclusive", 536870912)
	constantAdd(CONST_OS_FILEMODE_TEMPORARY, "os.ModeTemporary", 268435456)
	constantAdd(CONST_OS_FILEMODE_SYMLINK, "os.ModeSymlink", 134217728)
	constantAdd(CONST_OS_FILEMODE_DEVICE, "os.ModeDevice", 67108864)
	constantAdd(CONST_OS_FILEMODE_NAMED_PIPE, "os.ModeNamedPipe", 33554432)
	constantAdd(CONST_OS_FILEMODE_SOCKET, "os.ModeSocket", 16777216)
	constantAdd(CONST_OS_FILEMODE_SETUID, "os.ModeSetuid", 8388608)
	constantAdd(CONST_OS_FILEMODE_SETGID, "os.ModeSetgid", 4194304)
	constantAdd(CONST_OS_FILEMODE_CHAR_DEVICE, "os.ModeCharDevice", 2097152)
	constantAdd(CONST_OS_FILEMODE_STICKY, "os.ModeSticky", 1048576)
	constantAdd(CONST_OS_FILEMODE_IRREGULAR, "os.ModeIrregular", 524288)
	constantAdd(CONST_OS_FILEMODE_PERM, "os.ModePerm", 511)

	constantAdd(CONST_OS_SEEK_SET, "os.SEEK_SET", OsSeekSet)
	constantAdd(CONST_OS_SEEK_CUR, "os.SEEK_CUR", OsSeekCurrent)
	constantAdd(CONST_OS_SEEK_END, "os.SEEK_END", OsSeekEnd)
	OsprocConstantsInit(constantAdd)
}
