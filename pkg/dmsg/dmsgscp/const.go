// Package dmsgscp pkg/dmsg/dmsgscp/const.go c3-net-dmsg
//
// scp over dmsg wire constants, default port and the host's safety caps.
package dmsgscp

// Dmsg port constants. Port 23 is chosen to sit next to dmsgpty's port 22.
const (
	// DefaultPort is the default dmsg port the dmsgscp Host listens
	// on. Operators may override via config.
	DefaultPort = uint16(23)
)

// Wire framing bytes, a subset of OpenSSH's scp format with an ack after every header and
// payload and an error prefix.
const (
	// AckByte acknowledges a valid header or completed payload.
	AckByte byte = 0x00
	// WarnPrefix marks a non-fatal warning line — sender or receiver
	// may continue after consuming the line.
	WarnPrefix byte = 0x01
	// FatalPrefix marks a fatal error line — the recipient must abort
	// the transfer once it consumes the line.
	FatalPrefix byte = 0x02
)

// Role markers on the first line, `<ROLE> <path>\n`, say whether the caller pulls (SOURCE) or
// pushes (SINK). The path is relative to the host's rootDir.
const (
	// RoleSource requests a download, where the host reads the file and sends it.
	RoleSource = "SOURCE"
	// RoleSink is sent by a client requesting an upload — the host
	// plays the "sink" role (reads payload from wire, writes to disk).
	RoleSink = "SINK"
	// RoleList asks what a path or a pattern with wildcards names.
	RoleList = "LIST"
	// RoleTree is RoleList with all that is in the folders.
	RoleTree = "TREE"
	// RoleMkdir makes a folder.
	RoleMkdir = "MKDIR"
	// RoleGet and RolePut copy a file without waiting, see batch.go.
	RoleGet = "GET"
	RolePut = "PUT"

	// roleUnknownText starts the answer to a role the host does not have.
	roleUnknownText = "unknown role"
	// notFoundText starts the answer to a list of a path that is not there.
	notFoundText = "no such file or folder"
)

// Safety caps for the header parser only, against huge header lines. File size is not capped.
const (
	// MaxNameLen caps the basename in a `C` or `D` header.
	MaxNameLen = 255
	// MaxHeaderLen caps the entire header line (`C<mode> <size> <name>\n`).
	// 1 KiB is well above MaxNameLen + the fixed fields.
	MaxHeaderLen = 1024
	// MaxPathLen caps a path relative to the served folder. A host before
	// 1.3.139 takes MaxNameLen at most.
	MaxPathLen = 4096
	// MaxLineLen caps a role line and a list entry.
	MaxLineLen = MaxPathLen + 64
)
