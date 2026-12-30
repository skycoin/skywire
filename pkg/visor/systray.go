//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/systray.go c3-vis-core
package visor

import (
	"context"

	"fyne.io/systray"

	"github.com/skycoin/skywire/pkg/cipher"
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

	systray.Run(getOnGUIReady(sysTrayIcon, conf, "quit"), onGUIQuit)

}

// RunTrayOnly runs only the system tray, no in-process visor. It uses the local RPC of the
// visor serving cli_addr and retries until one is up (`skywire visor --systray-only`).
func RunTrayOnly(rpcAddr string) {
	if !trayFirst() {
		return
	}
	sysTrayIcon, err := readSysTrayIcon()
	if err != nil {
		mLog.WithError(err).Fatalln("Failed to read system tray icon")
	}

	conf, err := trayConfig(rpcAddr)
	if err != nil {
		mLog.WithError(err).Fatalln("Failed to make the config of the tray")
	}

	systray.Run(getOnGUIReady(sysTrayIcon, conf, "icon-close"), onGUIQuit)
}

// trayConfig does not read the config file of the visor. It holds the secret key and should
// be root-only, and the tray is unprivileged. The UI link is enabled after a live probe.
func trayConfig(rpcAddr string) (*visorconfig.V1, error) {
	common, err := visorconfig.NewCommon(nil, "", new(cipher.SecKey))
	if err != nil {
		return nil, err
	}
	conf := visorconfig.MakeBaseConfig(common, false, nil, nil)
	conf.CLIAddr = rpcAddr
	conf.Hypervisor = &visorconfig.HypervisorConfig{HTTPAddr: ":8000"}
	return conf, nil
}
