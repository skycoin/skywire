//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/gui.go c3-vis-core
package visor

import (
	"errors"
	"fmt"
	"net"
	"net/rpc"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/systray"
	"github.com/gen2brain/dlgs"
	"github.com/toqueteos/webbrowser"

	"github.com/skycoin/skywire/pkg/hostservice"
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
	mVisorStopped   *systray.MenuItem // a gray line, shown while no visor answers
	mServiceStart   *systray.MenuItem // shown while the service is stopped
	mServiceStop    *systray.MenuItem // shown while the service runs
	mServiceBoot    *systray.MenuItem // checkbox: the service starts with the computer

	vpnTray   *appTray
	proxyTray *appTray

	// vpnPageAddr is set when mVPNLink is enabled.
	vpnPageAddr atomic.Pointer[string]

	trayVisorAnswers atomic.Bool
)

// appTray holds the submenu items of a client app (VPN or skysocks), so both share the
// status poller, server list and connect button.
type appTray struct {
	name     string // launcher app name (skyenv.VPNClientName / SkysocksClientName)
	services func(visor visorapi.API, version, country string) ([]servicedisc.Service, error)

	menu    *systray.MenuItem
	status  *systray.MenuItem
	button  *systray.MenuItem
	list    *systray.MenuItem // the submenu of servers
	servers []*systray.MenuItem

	mx         sync.Mutex
	lastStatus int
}

// getOnGUIReady creates func to run on GUI startup.
// quitText names what the last entry of the menu does.
func getOnGUIReady(icon []byte, conf *visorconfig.V1, quitText string) func() {
	doneCh := make(chan bool, 1)
	logger := logging.NewMasterLogger()
	logger.SetLevel(logging.InfoLevel)

	return func() {
		systray.SetTemplateIcon(icon, icon)
		initServiceBtns()
		initUIBtns(conf)
		initClientBtns()
		initVisorControlBtns(conf)
		initAdvancedButton()
		mQuit = systray.AddMenuItem(trayText(quitText), "")
		trayVisorAnswersSet(false)
		rpcC = &trayRPC{addr: conf.CLIAddr, log: logger.PackageLogger("systray:rpc_client")}
		go handleUserInteraction(conf, doneCh)
		go visorPollsStart(conf, rpcC)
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

	go func() {
		for ; ; time.Sleep(trayRPCPoll) {
			if isHypervisorRunning(hvAddr) {
				mOpenHypervisor.Enable()
			} else {
				mOpenHypervisor.Disable()
			}
		}
	}()
}

// initServiceBtns adds what the menu shows about the service. The rest of the menu waits for
// a visor, so these buttons have their own goroutines.
func initServiceBtns() {
	mVisorStopped = systray.AddMenuItem(trayText("visor-stopped"), "")
	mVisorStopped.Disable()
	mServiceStart = systray.AddMenuItem(trayText("service-start"), "")
	mServiceStop = systray.AddMenuItem(trayText("service-stop"), "")
	mServiceBoot = systray.AddMenuItemCheckbox(trayText("service-boot"), "", false)
	trayVisorStoppedShow(true)
	go func() {
		for ; ; time.Sleep(trayRPCPoll) {
			serviceBtnsUpdate(hostservice.ConsentService())
		}
	}()
	go func() {
		for {
			var err error
			select {
			case <-mServiceStart.ClickedCh:
				var service hostservice.Service
				if service, _, err = hostservice.ConsentService(); err == nil {
					err = service.StartWithConsent()
				}
			case <-mServiceStop.ClickedCh:
				var service hostservice.Service
				if service, _, err = hostservice.ConsentService(); err == nil {
					err = service.StopWithConsent()
				}
			case <-mServiceBoot.ClickedCh:
				var service hostservice.Service
				var status hostservice.Status
				if service, status, err = hostservice.ConsentService(); err == nil {
					err = service.BootSetWithConsent(!status.Boot)
				}
			}
			if err != nil {
				mLog.WithError(err).Error("failed to change the service")
			}
		}
	}()
}

// serviceBtnsUpdate hides the buttons where the tray cannot control a service.
func serviceBtnsUpdate(_ hostservice.Service, status hostservice.Status, err error) {
	if err != nil {
		mServiceStart.Hide()
		mServiceStop.Hide()
		mServiceBoot.Hide()
		return
	}
	// A visor that answers without the service was started by hand, and the service waits for it.
	if status.Running || trayVisorAnswers.Load() {
		mServiceStart.Hide()
	} else {
		mServiceStart.Show()
	}
	if status.Running {
		mServiceStop.Show()
	} else {
		mServiceStop.Hide()
	}
	mServiceBoot.Show()
	if status.Boot {
		mServiceBoot.Check()
	} else {
		mServiceBoot.Uncheck()
	}
}

func trayVisorStoppedShow(stopped bool) {
	if stopped {
		systray.SetTooltip(trayText("visor-stopped"))
		mVisorStopped.Show()
	} else {
		systray.SetTooltip("Skywire")
		mVisorStopped.Hide()
	}
}

// trayVisorAnswersSet grays out what needs a visor while none answers.
func trayVisorAnswersSet(answers bool) {
	trayVisorAnswers.Store(answers)
	trayVisorStoppedShow(!answers)
	for _, item := range []*systray.MenuItem{vpnTray.menu, proxyTray.menu, mSuspend, mAutoconnect} {
		if answers {
			item.Enable()
		} else {
			item.Disable()
		}
	}
	if answers && vpnPageAddr.Load() != nil {
		mVPNLink.Enable()
	} else {
		mVPNLink.Disable()
	}
}

// vpnLinkWait enables the link to the VPN page once the visor has a VPN client. A tray beside
// a service may not read the config, so it asks the visor.
func vpnLinkWait(conf *visorconfig.V1, visor *trayRPC) {
	hvAddr := getHVAddr(conf)
	if hvAddr == "" || isRoot() {
		return
	}
	for {
		if overview, err := visor.client().Overview(); err == nil {
			if addr := getVPNAddr(hvAddr, overview); addr != "" && isHypervisorRunning(hvAddr) {
				vpnPageAddr.Store(&addr)
				mVPNLink.Enable()
				return
			}
		}
		time.Sleep(trayRPCPoll)
	}
}

// initClientBtns builds the VPN and skysocks-proxy client submenus.
func initClientBtns() {
	vpnTray = &appTray{name: skyenv.VPNClientName, services: visorapi.API.VPNServers}
	proxyTray = &appTray{name: skyenv.SkysocksClientName, services: visorapi.API.ProxyServers}

	initClientTray(vpnTray, "VPN")
	initClientTray(proxyTray, trayText("proxy"))
}

// visorPollsStart waits for a visor and then keeps the menu in line with it.
func visorPollsStart(conf *visorconfig.V1, visor *trayRPC) {
	visor.connect()
	go vpnLinkWait(conf, visor)
	for _, t := range []*appTray{vpnTray, proxyTray} {
		go appStatusBtn(t, visor)
		go func() { serversBtn(t, t.list, trayServersWait(visor, t.services, trayServersPoll), visor) }()
	}
	visorControlPoll(visor)
}

// initClientTray adds the submenu items of one appTray.
func initClientTray(t *appTray, label string) {
	t.menu = systray.AddMenuItem(label, "")
	t.status = t.menu.AddSubMenuItem(trayText("disconnected"), "")
	t.status.Disable()
	t.button = t.menu.AddSubMenuItem(trayText("connect"), "")

	t.list = t.menu.AddSubMenuItem(trayText("servers"), "")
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
					t.status.Enable() // a disabled line is gray, which looks like off
					t.button.SetTitle(trayText("disconnect"))
					t.lastStatus = 1
				}
			} else {
				if t.lastStatus != 2 {
					t.status.SetTitle(trayText("connecting"))
					t.status.Disable()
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
				t.status.Disable()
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
}

// visorControlPoll keeps the Suspend/Resume toggle label and the
// autoconnect checkbox in sync with the visor's actual state.
func visorControlPoll(visor *trayRPC) {
	answered := false
	for {
		suspended, err := visor.suspended()
		_, visorError := errors.AsType[rpc.ServerError](err)
		if answers := err == nil || visorError; answers != answered {
			trayVisorAnswersSet(answers)
			answered = answers
		}
		if err == nil {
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

func handleVPNLinkButton() {
	addr := vpnPageAddr.Load()
	if addr == nil {
		return
	}
	if err := webbrowser.Open(*addr); err != nil {
		mLog.WithError(err).Error("failed to open link")
	}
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
			handleVPNLinkButton()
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

// getVPNAddr is the page of the VPN client, or empty when the visor has none.
func getVPNAddr(hvAddr string, overview *visorapi.Overview) string {
	for _, app := range overview.Apps {
		if app.Name == skyenv.VPNClientName {
			return hvAddr + "/vpn/" + overview.PubKey.Hex() + "/status"
		}
	}
	return ""
}
