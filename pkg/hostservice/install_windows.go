//go:build windows && !tinygo

// Package hostservice pkg/hostservice/install_windows.go c2-vis-service
package hostservice

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
	"github.com/skycoin/skywire/pkg/util/pathutil"
)

const (
	registryKey = `Software\Skycoin\Skywire`
	// resumeValue is set while the installer replaces the files of a running service.
	resumeValue = "ServiceResume"

	restartDelay     = 20 * time.Second // as RestartSec in init/skywire.service
	restartCountDays = 1

	accessAdmins = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	accessUsers  = accessAdmins + "(A;OICI;0x1200a9;;;BU)" // normal users read and run
)

// Install closes the folders of Skywire for changes by normal users, and registers the
// service. A registered service keeps its start type. A new one is started by hand.
func Install() error {
	dir := filepath.FromSlash(skyenv.SkywirePath)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Dir(exe), filepath.Clean(dir)) {
		return errors.New("only the skywire.exe of the Windows installer can be the service")
	}
	if err := errors.Join(privilegesEnable("SeRestorePrivilege", "SeTakeOwnershipPrivilege"), foldersClose(dir)); err != nil {
		// A service with files that a normal user can change would make him administrator.
		return errors.Join(fmt.Errorf("the service is not registered: %w", err), Uninstall())
	}
	return register(exe)
}

func register(exe string) error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect() //nolint:errcheck
	config := mgr.Config{
		ServiceType:  windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:    mgr.StartManual,
		ErrorControl: mgr.ErrorNormal,
		DisplayName:  "Skywire",
		Description:  "The Skywire visor. Its web page is at http://127.0.0.1:8000.",
	}
	service, err := manager.OpenService(Name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		service, err = manager.CreateService(Name, exe, config, "visor", "-p")
	} else if err == nil {
		var old mgr.Config
		if old, err = service.Config(); err == nil {
			config.StartType = old.StartType
			config.DelayedAutoStart = old.DelayedAutoStart
			config.ServiceStartName = old.ServiceStartName
			config.BinaryPathName = syscall.EscapeArg(exe) + " visor -p"
			err = service.UpdateConfig(config)
		}
	}
	if err != nil {
		return err
	}
	defer service.Close() //nolint:errcheck
	restart := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: restartDelay}
	return errors.Join(
		service.SetRecoveryActions([]mgr.RecoveryAction{restart, restart, restart}, restartCountDays*24*60*60),
		service.SetRecoveryActionsOnNonCrashFailures(true),
		trayAtLoginSet(config.StartType == mgr.StartAutomatic))
}

// Uninstall stops and removes the service.
func Uninstall() error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect() //nolint:errcheck
	service, err := manager.OpenService(Name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer service.Close() //nolint:errcheck
	return errors.Join(serviceStop(service), service.Delete(), trayAtLoginSet(false))
}

// Pause stops a running service for an update, and notes it and the open tray icons for Resume.
func Pause() error {
	trayErr := trayPause()
	err := Service{}.change("stop", windows.SERVICE_STOP, func(service *mgr.Service) error {
		status, err := service.Query()
		if err != nil || status.State == svc.Stopped {
			return err
		}
		key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, registryKey, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer key.Close() //nolint:errcheck
		return errors.Join(key.SetDWordValue(resumeValue, 1), serviceStop(service))
	}, nil)
	if errors.Is(err, ErrNotInstalled) {
		return trayErr
	}
	return errors.Join(trayErr, err)
}

// Resume starts the service that Pause stopped, which opens the tray icons again. They are
// opened here when the service did not run.
func Resume() error {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, registryKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return trayResume()
	}
	if err != nil {
		return err
	}
	defer key.Close() //nolint:errcheck
	if _, _, err := key.GetIntegerValue(resumeValue); errors.Is(err, registry.ErrNotExist) {
		return trayResume()
	}
	return errors.Join(key.DeleteValue(resumeValue), Service{}.Start())
}

// foldersClose lets only administrators change the install folder dir and the folder of
// skywire.conf. The configs hold the secret key, so normal users cannot read them.
func foldersClose(dir string) error {
	if err := foreignCheck(dir); err != nil {
		return err
	}
	conf := skyenvfile.DefaultPath()
	if err := os.MkdirAll(filepath.Dir(conf), 0o755); err != nil { //nolint:gosec
		return err
	}
	if err := foreignConfMove(conf); err != nil {
		return err
	}
	for _, folder := range []string{filepath.Dir(conf), dir} {
		// Top down, so that nobody can add a file to a folder that was done already.
		if err := filepath.WalkDir(folder, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return pathutil.AccessSet(path, accessOf(dir, path))
		}); err != nil {
			return err
		}
	}
	return nil
}

func accessOf(dir, path string) string {
	name := strings.ToLower(filepath.Base(path))
	if strings.EqualFold(filepath.Dir(path), dir) && strings.HasPrefix(name, "skywire-config") {
		return accessAdmins
	}
	return accessUsers
}

// installNames are the files and folders of an install, next to those that start with skywire.
var installNames = []string{"apps", "contacts", "deployment-services.json", "dmsg-async", "dmsghttp-config.json", "ico.ico",
	"local", "mail", "new.update", "services-config.json", "skyhw.exe", "update", "users.db", "wintun.dll"}

// foreignCheck refuses a folder with files of others, such as D:\ or a desktop, whose
// access list must not change. Program Files is closed to normal users already.
func foreignCheck(dir string) error {
	if programs := os.Getenv("ProgramFiles"); programs != "" && strings.EqualFold(filepath.Dir(dir), programs) {
		return nil
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.Join(fmt.Errorf("%s is a link, install Skywire into a real folder", dir), err)
	}
	if filepath.Dir(dir) == dir {
		return fmt.Errorf("%s is a whole drive, install Skywire into a folder of its own", dir)
	}
	if closed, err := folderClosed(dir); err != nil || closed {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := foreignEntryCheck(dir, entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

// foreignEntryCheck refuses the file name in dir when it is not a part of Skywire. A folder
// named Skywire may hold other files, such as uploads, but no programs a user put there.
func foreignEntryCheck(dir, name string) error {
	lower := strings.ToLower(name)
	switch {
	case strings.HasPrefix(lower, "skywire") || slices.Contains(installNames, lower):
		return nil
	case !strings.EqualFold(filepath.Base(dir), "Skywire"):
		return fmt.Errorf("%s holds %q, which is not a file of Skywire. Install Skywire into a folder of its own", dir, name)
	case slices.Contains([]string{".dll", ".exe"}, filepath.Ext(lower)):
		return fmt.Errorf("%s holds %q, a program that is not a part of Skywire. Move it to another folder", dir, name)
	}
	return nil
}

// folderClosed reports whether foldersClose did dir before. Only administrators could add
// files since then.
func folderClosed(dir string) (bool, error) {
	found, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	wanted, err := windows.SecurityDescriptorFromString(accessUsers)
	if err != nil {
		return false, err
	}
	// Windows adds the flag AI for inheritance, which a protected list does not use.
	return strings.Replace(found.String(), "D:PAI", "D:P", 1) == wanted.String(), nil
}

// foreignConfMove renames a skywire.conf that a normal user wrote. Everybody can create
// files under ProgramData, and this one configures a privileged service.
func foreignConfMove(conf string) error {
	found, err := windows.GetNamedSecurityInfo(conf, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	owner, _, err := found.Owner()
	if err != nil {
		return err
	}
	if owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || owner.IsWellKnown(windows.WinLocalSystemSid) {
		return nil
	}
	return os.Rename(conf, conf+".not-used-"+time.Now().Format("2006-01-02_15-04-05"))
}

// privilegesEnable lets an administrator change files that do not list him.
func privilegesEnable(names ...string) error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close() //nolint:errcheck
	for _, name := range names {
		text, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return err
		}
		privileges := windows.Tokenprivileges{PrivilegeCount: 1}
		privileges.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
		if err := windows.LookupPrivilegeValue(nil, text, &privileges.Privileges[0].Luid); err != nil {
			return err
		}
		if err := windows.AdjustTokenPrivileges(token, false, &privileges, 0, nil, nil); err != nil {
			return err
		}
	}
	return nil
}
