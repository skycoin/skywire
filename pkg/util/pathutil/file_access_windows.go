//go:build windows

// Package pathutil pkg/util/pathutil/file_access_windows.go c0-com-util
package pathutil

import (
	"os"

	"golang.org/x/sys/windows"
)

// FileRestrict lets only the user of this process, the administrators and the system open
// the file or socket at path. os.Chmod does not change who may open a file on Windows.
func FileRestrict(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	return AccessSet(path, "D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;"+user.User.Sid.String()+")")
}

// AccessSet replaces the access list of path, and its owner when sddl names one. Nothing is
// inherited from the folder. A link is changed itself, not what it points to.
func AccessSet(path, sddl string) error {
	wanted, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := wanted.DACL()
	if err != nil {
		return err
	}
	access := uint32(windows.READ_CONTROL | windows.WRITE_DAC)
	parts := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	owner, _, err := wanted.Owner()
	if err == nil && owner != nil {
		access |= windows.WRITE_OWNER
		parts |= windows.OWNER_SECURITY_INFORMATION
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return &os.PathError{Op: "access", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle) //nolint:errcheck
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, parts, owner, nil, dacl, nil); err != nil {
		return &os.PathError{Op: "access", Path: path, Err: err}
	}
	return nil
}

// fileOwnerCopy gives the file at path the access list of target when that is its own.
// An inherited one comes from the folder already.
func fileOwnerCopy(path, target string, _ os.FileInfo) error {
	old, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := old.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return nil
	}
	return AccessSet(path, old.String())
}
