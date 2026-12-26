//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/systray.go c3-vis-core
package visor

import (
	"context"

	"fyne.io/systray"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// RunSystray runs the visor and its system tray in one process. It needs a
// desktop session, and returns when the tray quits.
func RunSystray(conf *visorconfig.V1, opts Options) {
	sysTrayIcon, err := readSysTrayIcon()
	if err != nil {
		mLog.WithError(err).Fatalln("Failed to read system tray icon")
	}

	go func() {
		err := run(context.Background(), conf, opts)
		if err != nil {
			mLog.WithError(err).Fatal("a fatal error occurred")
		}
		systray.Quit()
	}()

	systray.Run(getOnGUIReady(sysTrayIcon, conf), onGUIQuit)

}

// RunTrayOnly runs only the system tray, no in-process visor. It uses the local RPC of the
// visor serving cli_addr and retries until one is up (`skywire visor --systray-only`).
func RunTrayOnly(rpcAddr string) {
	sysTrayIcon, err := readSysTrayIcon()
	if err != nil {
		mLog.WithError(err).Fatalln("Failed to read system tray icon")
	}

	// Do not read the visor's config file here. It holds the secret key and should be root-only,
	// and the tray is unprivileged. The UI link is enabled only after a live probe.
	conf := visorconfig.MakeBaseConfig(nil, false, nil, nil)
	conf.CLIAddr = rpcAddr
	conf.Hypervisor = &visorconfig.HypervisorConfig{HTTPAddr: ":8000"}

	systray.Run(getOnGUIReady(sysTrayIcon, conf), onGUIQuit)
}
