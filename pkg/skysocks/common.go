// Package skysocks pkg/skysocks/common.go c4-app-proxy
package skysocks

import (
	"time"

	ipc "github.com/0magnet/golang-ipc"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

func listenIPC(ipcClient *ipc.Client, appName string, log logging.FieldLogger, onClose func()) {
	time.Sleep(5 * time.Second)
	if ipcClient == nil {
		log.Error("Unable to create IPC Client: server is non-existent")
		return
	}
	for {
		m, err := ipcClient.Read()
		if err != nil {
			// A read error is terminal because golang-ipc closes the channel, and continuing would
			// spin the loop. Stop the handler and run onClose.
			log.Errorf("%s IPC read error, stopping IPC handler: %v", appName, err)
			break
		}

		if m != nil {
			if m.MsgType == skyenv.IPCShutdownMessageType {
				log.Infof("Stopping %s via IPC", appName)
				break
			}
		}

	}
	onClose()
}
