//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/gui.go c3-vis-core
package visor

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/systray"
	"github.com/gen2brain/dlgs"
	"github.com/toqueteos/webbrowser"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/static/icons"
)

// TODO @alexadhy : Show VPN status, list all vpn servers, quick dial

var iconFS = &icons.Assets

var (
	stopVisorFnMx sync.Mutex
	stopVisorFn   func()
	rpcC          *trayRPC
)

var (
	guiStopped atomic.Int32
)

var (
	mOpenHypervisor *systray.MenuItem
	mVPNLink        *systray.MenuItem
	mUninstall      *systray.MenuItem
	mSuspend        *systray.MenuItem // toggle: suspend / resume the visor
	mAutoconnect    *systray.MenuItem // checkbox: public autoconnect on/off
	mQuit           *systray.MenuItem

	vpnTray   *appTray
	proxyTray *appTray
)

// appTray holds the submenu items of a client app (VPN or skysocks), so both share the
// status poller, server list and connect button.
type appTray struct {
	name     string // launcher app name (skyenv.VPNClientName / SkysocksClientName)
	services func(visor visorapi.API, version, country string) ([]servicedisc.Service, error)

	menu    *systray.MenuItem
	status  *systray.MenuItem
	button  *systray.MenuItem
	servers []*systray.MenuItem

	mx         sync.Mutex
	lastStatus int
}

// getOnGUIReady creates func to run on GUI startup.
func getOnGUIReady(icon []byte, conf *visorconfig.V1) func() {
	doneCh := make(chan bool, 1)
	logger := logging.NewMasterLogger()
	logger.SetLevel(logging.InfoLevel)

	return func() {
		systray.SetTemplateIcon(icon, icon)
		systray.SetTooltip("Skywire")
		initUIBtns(conf)
		initClientBtns(conf, logger)
		initVisorControlBtns(conf)
		initAdvancedButton()
		initQuitBtn()
		go handleUserInteraction(conf, doneCh)
	}
}

// onGUIQuit is executed on GUI exit.
func onGUIQuit() {
}

// readSysTrayIcon reads system tray icon.
func readSysTrayIcon() (contents []byte, err error) {
	contents, err = iconFS.ReadFile(iconName)

	if err != nil {
		err = fmt.Errorf("failed to read icon: %w", err)
	}

	return contents, err
}

// Stop stops visor and quits GUI app.
func Stop() {
	if !guiStopped.CompareAndSwap(0, 1) {
		return
	}
	stopVisor()

	systray.Quit()
}

func initAdvancedButton() {
	mAdvancedButton := systray.AddMenuItem(trayText("advanced"), "")
	mUninstall = mAdvancedButton.AddSubMenuItem(trayText("uninstall"), "")

	// if it's not installed via package, hide the uninstall button
	if !checkIsPackage() {
		mAdvancedButton.Hide()
	}
}

func initUIBtns(vc *visorconfig.V1) {
	mOpenHypervisor = systray.AddMenuItem(trayText("open-hypervisor"), "")
	mVPNLink = systray.AddMenuItem(trayText("open-vpn"), "")
	hvAddr := getHVAddr(vc)
	mVPNLink.Disable()
	mOpenHypervisor.Disable()

	// Hide the two browser links without a hypervisor or when running as root, which cannot
	// open the desktop user's browser. The other controls stay.
	if hvAddr == "" || isRoot() {
		mOpenHypervisor.Hide()
		mVPNLink.Hide()
		return
	}

	// wait for the vpn client to start in the background
	// if it's not started or if it isn't alive just disable the link.
	go func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()

		// we simply wait till the hypervisor is up
		for {
			<-t.C
			if mOpenHypervisor.Disabled() {
				if isHypervisorRunning(hvAddr) {
					mOpenHypervisor.Enable()
				}
			} else {
				if isVPNExists(vc) {
					mVPNLink.Enable()
					return
				}
			}
		}
	}()
}

// initClientBtns builds the VPN and skysocks-proxy client submenus.
func initClientBtns(conf *visorconfig.V1, logger *logging.MasterLogger) {
	rpcLogger := logger.PackageLogger("systray:rpc_client")
	rpcC = trayRPCConnect(conf.CLIAddr, rpcLogger)

	vpnTray = &appTray{name: skyenv.VPNClientName, services: visorapi.API.VPNServers}
	proxyTray = &appTray{name: skyenv.SkysocksClientName, services: visorapi.API.ProxyServers}

	initClientTray(vpnTray, "VPN")
	initClientTray(proxyTray, trayText("proxy"))
}

// initClientTray wires one appTray's submenu items and starts its pollers.
func initClientTray(t *appTray, label string) {
	t.menu = systray.AddMenuItem(label, "")
	t.status = t.menu.AddSubMenuItem(trayText("disconnected"), "")
	t.status.Disable()
	t.button = t.menu.AddSubMenuItem(trayText("connect"), "")

	serversList := t.menu.AddSubMenuItem(trayText("servers"), "")
	go appStatusBtn(t, rpcC)
	go func() {
		serversBtn(t, serversList, trayServersWait(rpcC, t.services, trayServersPoll), rpcC)
	}()
}

// appStatusBtn polls the client app's connection summary into the tray.
// lastStatus is 0 off, 1 alive, 2 connecting, 3 just requested.
func appStatusBtn(t *appTray, visor *trayRPC) {
	for {
		t.mx.Lock()
		stats, _ := visor.client().GetAppConnectionsSummary(t.name) //nolint:errcheck
		if len(stats) == 1 {
			if stats[0].Alive {
				if t.lastStatus != 1 {
					t.status.SetTitle(trayText("connected"))
					t.button.SetTitle(trayText("disconnect"))
					t.lastStatus = 1
				}
			} else {
				if t.lastStatus != 2 {
					t.status.SetTitle(trayText("connecting"))
					t.button.SetTitle(trayText("disconnect"))
					t.lastStatus = 2
				}
			}
		} else {
			if t.lastStatus != 0 {
				if t.lastStatus == 2 || t.lastStatus == 3 {
					t.status.SetTitle(trayText("failed"))
				} else {
					t.status.SetTitle(trayText("disconnected"))
				}
				t.button.SetTitle(trayText("connect"))
				t.lastStatus = 0
			}
		}
		t.mx.Unlock()
		time.Sleep(2 * time.Second)
	}
}

// serversBtn lists the servers and connects to the one that is clicked.
func serversBtn(t *appTray, list *systray.MenuItem, services []servicedisc.Service, visor *trayRPC) {
	for i := range services {
		t.servers = append(t.servers, list.AddSubMenuItemCheckbox(trayServerTitle(&services[i]), "", false))
	}
	btnChannel := make(chan int)
	for index, server := range t.servers {
		go func(chn chan int, server *systray.MenuItem, index int) {
			for range server.ClickedCh {
				chn <- index
			}
		}(btnChannel, server, index)
	}

	for {
		selected := <-btnChannel
		selectedServer := t.servers[selected]
		for _, server := range t.servers {
			server.Uncheck()
			server.Enable()
		}
		selectedServer.Check()
		selectedServer.Disable()
		pk := services[selected].Addr.PubKey()

		rpcClient := visor.client()
		rpcClient.StopApp(t.name)      //nolint:errcheck,gosec
		rpcClient.SetAppPK(t.name, pk) //nolint:errcheck,gosec
		t.mx.Lock()
		t.lastStatus = 3
		t.mx.Unlock()
		rpcClient.StartApp(t.name) //nolint:errcheck,gosec
	}
}

func handleAppButton(t *appTray, rpcClient visorapi.API) {
	stats, _ := rpcClient.GetAppConnectionsSummary(t.name) //nolint:errcheck
	if len(stats) == 1 {
		rpcClient.StopApp(t.name) //nolint:errcheck,gosec
	} else {
		t.mx.Lock()
		t.lastStatus = 3
		t.mx.Unlock()
		rpcClient.StartApp(t.name) //nolint:errcheck,gosec
	}
}

// initVisorControlBtns adds the Suspend/Resume toggle and the public-autoconnect
// checkbox.
func initVisorControlBtns(conf *visorconfig.V1) {
	mSuspend = systray.AddMenuItem(trayText("suspend"), trayText("suspend-hint"))
	mAutoconnect = systray.AddMenuItemCheckbox(trayText("autoconnect"), trayText("autoconnect-hint"), conf.Transport != nil && conf.Transport.PublicAutoconnect)
	go visorControlPoll(rpcC)
}

// visorControlPoll keeps the Suspend/Resume toggle label and the
// autoconnect checkbox in sync with the visor's actual state.
func visorControlPoll(visor *trayRPC) {
	for {
		if suspended, err := visor.suspended(); err == nil {
			if suspended {
				mSuspend.SetTitle(trayText("resume"))
			} else {
				mSuspend.SetTitle(trayText("suspend"))
			}
		}
		time.Sleep(2 * time.Second)
	}
}

// handleSuspendButton toggles the visor between running and suspended.
func handleSuspendButton(rpcClient visorapi.API) {
	if rpcClient == nil {
		return
	}
	suspended, err := rpcClient.Suspended()
	if err != nil {
		mLog.WithError(err).Error("failed to query suspend state")
		return
	}
	if suspended {
		if err := rpcClient.Resume(); err != nil {
			mLog.WithError(err).Error("failed to resume visor")
		}
		return
	}
	if err := rpcClient.Suspend(); err != nil {
		mLog.WithError(err).Error("failed to suspend visor")
	}
}

// handleAutoconnectButton toggles public autoconnect and reflects the new
// state in the checkbox.
func handleAutoconnectButton(rpcClient visorapi.API) {
	if rpcClient == nil {
		return
	}
	enable := !mAutoconnect.Checked()
	if err := rpcClient.SetPublicAutoconnect(enable); err != nil {
		mLog.WithError(err).Error("failed to toggle public autoconnect")
		return
	}
	if enable {
		mAutoconnect.Check()
	} else {
		mAutoconnect.Uncheck()
	}
}

func handleVPNLinkButton(conf *visorconfig.V1) {
	vpnAddr := getVPNAddr(conf)

	if vpnAddr == "" {
		mVPNLink.Disable()
		mLog.Error("empty vpn URL address")
		return // do nothing
	}

	if err := webbrowser.Open(vpnAddr); err != nil {
		mLog.WithError(err).Error("failed to open link")
	}
}

func initQuitBtn() {
	mQuit = systray.AddMenuItem(trayText("quit"), "")
}

func handleUserInteraction(conf *visorconfig.V1, doneCh chan<- bool) {
	for {
		select {
		case <-mOpenHypervisor.ClickedCh:
			handleOpenHypervisor(conf)
		case <-vpnTray.button.ClickedCh:
			handleAppButton(vpnTray, rpcC.client())
		case <-proxyTray.button.ClickedCh:
			handleAppButton(proxyTray, rpcC.client())
		case <-mVPNLink.ClickedCh:
			handleVPNLinkButton(conf)
		case <-mSuspend.ClickedCh:
			handleSuspendButton(rpcC.client())
		case <-mAutoconnect.ClickedCh:
			handleAutoconnectButton(rpcC.client())
		case <-mUninstall.ClickedCh:
			handleUninstall()
		case <-mQuit.ClickedCh:
			doneCh <- true
			Stop()
		}
	}
}

func handleOpenHypervisor(conf *visorconfig.V1) {
	if err := openHypervisor(conf); err != nil {
		mLog.WithError(err).Errorln("Failed to open hypervisor")
	}
}

func handleUninstall() {
	cond, err := dlgs.Question(trayText("uninstall"), trayText("uninstall-confirm"), true)
	if err != nil {
		return
	}
	if cond {
		mOpenHypervisor.Disable()
		mVPNLink.Disable()
		mUninstall.Disable()
		mQuit.Disable()

		stopVisor()

		if err := platformExecUninstall(); err != nil {
			mUninstall.Enable()
			mLog.WithError(err).Errorln("Failed to run deinstaller")
			return
		}
		systray.Quit()
	}
}

func stopVisor() {
	stopVisorFnMx.Lock()
	stop := stopVisorFn
	stopVisorFnMx.Unlock()

	if stop != nil {
		stop()
	}
}

func isHypervisorRunning(addr string) bool {
	_, hostPort, _ := strings.Cut(addr, "://")
	conn, err := net.DialTimeout("tcp", hostPort, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close() //nolint:errcheck,gosec
	return true
}

func openHypervisor(conf *visorconfig.V1) error {
	hvAddr := getHVAddr(conf)
	if hvAddr == "" {
		return nil
	}

	mLog.Infof("Opening hypervisor at %s", hvAddr)

	if err := webbrowser.Open(hvAddr); err != nil {
		return fmt.Errorf("failed to open link: %w", err)
	}

	return nil
}

func getHVAddr(conf *visorconfig.V1) string {
	if conf.Hypervisor == nil {
		return ""
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(conf.Hypervisor.HTTPAddr))
	if err != nil {
		return ""
	}
	// a UI that listens on every address is opened on this computer
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	scheme := "http://"
	if conf.Hypervisor.EnableTLS {
		scheme = "https://"
	}
	return scheme + net.JoinHostPort(host, port)
}

func isVPNExists(vc *visorconfig.V1) bool {
	status := false
	for _, app := range vc.Launcher.Apps {
		if app.Name == skyenv.VPNClientName {
			status = true
		}
	}

	return status
}

func getVPNAddr(conf *visorconfig.V1) string {
	hvAddr := getHVAddr(conf)
	if hvAddr == "" {
		return ""
	}

	return hvAddr + "/vpn/" + conf.PK.Hex() + "/status"
}
