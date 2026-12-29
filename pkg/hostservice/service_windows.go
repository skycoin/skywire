//go:build windows && !tinygo

// Package hostservice pkg/hostservice/service_windows.go c2-vis-service
package hostservice

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	rightsText = "this needs administrator rights. Open a terminal with \"Run as administrator\" and run: %s"

	changeTimeout = 45 * time.Second
	changePoll    = 200 * time.Millisecond
)

// open opens the service with only the rights in access, which a normal user has for a query.
func open(access uint32) (*mgr.Service, func(), error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, nil, err
	}
	name, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		return nil, nil, err
	}
	handle, err := windows.OpenService(manager, name, access)
	if err != nil {
		windows.CloseServiceHandle(manager) //nolint:errcheck,gosec
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			err = fmt.Errorf("%w. Register it with administrator rights: skywire service installer register", ErrNotInstalled)
		}
		return nil, nil, err
	}
	return &mgr.Service{Name: Name, Handle: handle}, func() {
		windows.CloseServiceHandle(handle)  //nolint:errcheck,gosec
		windows.CloseServiceHandle(manager) //nolint:errcheck,gosec
	}, nil
}

// change runs change on the service of the computer, and user for the current user.
func (s Service) change(verb string, access uint32, change func(*mgr.Service) error, user func() error) error {
	if s.User {
		return user()
	}
	service, done, err := open(access | windows.SERVICE_QUERY_STATUS | windows.SERVICE_QUERY_CONFIG)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return ErrRights{s.command(verb)}
	}
	if err != nil {
		return err
	}
	defer done()
	return change(service)
}

// Start starts the service now.
func (s Service) Start() error {
	return s.change("start", windows.SERVICE_START, serviceStart, userStart)
}

// Stop stops the service now.
func (s Service) Stop() error {
	return s.change("stop", windows.SERVICE_STOP, serviceStop, userStop)
}

// Restart stops the service if it runs and starts it.
func (s Service) Restart() error {
	return s.change("restart", windows.SERVICE_START|windows.SERVICE_STOP, func(service *mgr.Service) error {
		return errors.Join(serviceStop(service), serviceStart(service))
	}, func() error { return errors.Join(userStop(), userStart()) })
}

// Enable makes the service start at boot, or at login for the current user.
func (s Service) Enable() error {
	return s.change("enable", windows.SERVICE_CHANGE_CONFIG, startType(mgr.StartAutomatic), userEnable)
}

// Disable stops the service from starting at boot. It can still be started by hand.
func (s Service) Disable() error {
	return s.change("disable", windows.SERVICE_CHANGE_CONFIG, startType(mgr.StartManual), func() error { return valueDelete(runKey) })
}

func startType(kind uint32) func(*mgr.Service) error {
	return func(service *mgr.Service) error {
		return windows.ChangeServiceConfig(service.Handle, windows.SERVICE_NO_CHANGE, kind,
			windows.SERVICE_NO_CHANGE, nil, nil, nil, nil, nil, nil, nil)
	}
}

func serviceStart(service *mgr.Service) error {
	err := service.Start()
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING):
		return nil
	case errors.Is(err, windows.ERROR_SERVICE_DISABLED):
		return fmt.Errorf("the service is disabled. Run: %s", Service{}.command("enable"))
	case err != nil:
		return fmt.Errorf("the service did not start, see %s: %w", LogPath(), err)
	}
	return stateWait(service, svc.Running)
}

func serviceStop(service *mgr.Service) error {
	_, err := service.Control(svc.Stop)
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		// A stop is refused while an earlier stop is under way.
		if state, queryErr := service.Query(); queryErr != nil || state.State != svc.StopPending {
			return err
		}
	}
	return stateWait(service, svc.Stopped)
}

func stateWait(service *mgr.Service, wanted svc.State) error {
	for end := time.Now().Add(changeTimeout); ; time.Sleep(changePoll) {
		status, err := service.Query()
		if err != nil {
			return err
		}
		switch {
		case status.State == wanted:
			return nil
		case status.State == svc.Stopped:
			return fmt.Errorf("the service stopped again, see %s", LogPath())
		case time.Now().After(end):
			return fmt.Errorf("the service is still %q after %s", stateNames[status.State], changeTimeout)
		}
	}
}

var stateNames = map[svc.State]string{
	svc.Stopped:         "stopped",
	svc.StartPending:    "starting",
	svc.StopPending:     "stopping",
	svc.Running:         "running",
	svc.ContinuePending: "continuing",
	svc.PausePending:    "pausing",
	svc.Paused:          "paused",
}

// Status asks the service manager about the service. It needs no rights.
func (s Service) Status() (Status, error) {
	if s.User {
		return userStatus()
	}
	service, done, err := open(windows.SERVICE_QUERY_STATUS | windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return Status{}, err
	}
	defer done()
	status, err := service.Query()
	if err != nil {
		return Status{}, err
	}
	config, err := service.Config()
	if err != nil {
		return Status{}, err
	}
	return Status{
		Running: status.State != svc.Stopped && status.State != svc.StopPending,
		Boot:    config.StartType == mgr.StartAutomatic,
		State:   stateNames[status.State],
	}, nil
}
