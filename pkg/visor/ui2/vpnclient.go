// Package ui2 pkg/visor/ui2/vpnclient.go c3-vis-core
package ui2

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// The VPN client pages: status, servers and settings, as vpn-status,
// vpn-server-list and vpn-settings in the Angular UI. They drive the visor's
// vpn-client app.

// VPNClientApp is the app the pages drive.
const VPNClientApp = "vpn-client"

// VPNRouteOptionMax is maxRouteOption in vpn-status.component.ts.
const VPNRouteOptionMax = 8

// VPNClientPages are the sub pages, in tab order.
var VPNClientPages = []string{"status", "servers", "settings"}

// VPNServerLists are the server lists, in tab order (Lists in
// vpn-server-list.component.ts).
var VPNServerLists = []string{"public", "history", "favorites", "blocked"}

// VPNConn is the client's connections, summed as getVpnClientState does.
type VPNConn struct {
	LatencyMS float64
	UpBps     float64
	DownBps   float64
	Sent      uint64
	Received  uint64
	Error     string
	DurationS int64
	Live      bool
}

// VPNClient is what the three pages show.
type VPNClient struct {
	PK        string
	Installed bool
	Status    int
	Detail    string
	// State is the vpn.connection-info.state-* key of the connection.
	State      string
	Running    bool
	LastError  string
	ServerPK   string
	Server     VPNSavedServer
	Killswitch bool
	DNS        string
	MinHops    int
	PublicIP   string
	Country    string
	Conn       VPNConn
	Units      string
	IPLookup   bool
	// Remote is set when the page is not opened on the visor's own host,
	// as the Angular top bar's remote access warning.
	Remote bool
	Err    string
}

// VPNClientOf reads the pages' figures out of the visor summary. The caller
// adds the connections of a running client with VPNConnOf.
func VPNClientOf(pk string, sum *visorapi.Summary, saved VPNSaved) VPNClient {
	v := VPNClient{PK: pk, State: "vpn.connection-info.state-disconnected", Units: saved.Units(), IPLookup: saved.IPLookup()}
	if sum == nil {
		return v
	}
	v.MinHops = int(sum.MinHops)
	if ov := sum.Overview; ov != nil {
		v.PublicIP, v.Country = strings.TrimSpace(ov.PublicIP), ov.CountryCode
		for _, a := range ov.Apps {
			if a != nil && a.Name == VPNClientApp {
				v.appSet(a)
			}
		}
	}
	if v.ServerPK != "" {
		if s, ok := saved.Find(v.ServerPK); ok {
			v.Server = s
		}
	}
	return v
}

// ServerRowsOf reads the hypervisor's /api/services answer, a map by key,
// keeping the servers that offer one of the accept services.
func ServerRowsOf(body []byte, accept []string) ([]ServerRow, error) {
	var m map[string]struct {
		PK       string   `json:"pk"`
		Services []string `json:"services"`
		Country  string   `json:"country"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	var rows []ServerRow
	for _, e := range m {
		for _, s := range e.Services {
			if slices.Contains(accept, s) {
				rows = append(rows, ServerRow{PK: e.PK, Country: e.Country})
				break
			}
		}
	}
	return rows, nil
}

// appSet reads the app state as processAppData does.
func (v *VPNClient) appSet(a *appserver.AppState) {
	v.Installed, v.Status, v.Detail = true, int(a.Status), a.DetailedStatus
	v.Running = a.Status != appserver.AppStatusStopped && a.Status != appserver.AppStatusErrored
	switch {
	case !v.Running:
		if a.Status == appserver.AppStatusErrored {
			v.LastError = a.DetailedStatus
		}
	case a.DetailedStatus == appserver.AppDetailedStatusRunning:
		v.State = "vpn.connection-info.state-connected"
	case a.DetailedStatus == appserver.AppDetailedStatusShuttingDown:
		v.State = "vpn.connection-info.state-disconnecting"
	case a.DetailedStatus == appserver.AppDetailedStatusReconnecting:
		v.State = "vpn.connection-info.state-reconnecting"
	default:
		v.State = "vpn.connection-info.state-connecting"
	}
	v.ServerPK, _ = VPNArgValue(a.Args, "srv")
	ks, set := VPNArgValue(a.Args, "killswitch")
	v.Killswitch = set && (ks == "" || strings.EqualFold(ks, "true"))
	v.DNS, _ = VPNArgValue(a.Args, "dns")
}

// VPNArgValue finds -name or --name in an app's args, as "--name=v" or
// "--name v". set is whether it is there at all. A bool flag with no value
// gives "".
func VPNArgValue(args []string, name string) (value string, set bool) {
	// A repeated flag gives its last value, as the app's flag parser does.
	for i, a := range args {
		key, val, eq := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || key != name {
			continue
		}
		switch {
		case eq:
			value = val
		case i+1 < len(args) && !strings.HasPrefix(args[i+1], "-"):
			value = args[i+1]
		default:
			value = ""
		}
		set = true
	}
	return value, set
}

// VPNConnOf sums the client's connections: speeds and latency averaged,
// totals added, the longest duration, as getVpnClientState.
func VPNConnOf(conns []appserver.ConnectionSummary) VPNConn {
	var c VPNConn
	if len(conns) == 0 {
		return c
	}
	n := float64(len(conns))
	c.Live = true
	for _, x := range conns {
		c.LatencyMS += float64(x.Latency) / float64(time.Millisecond) / n
		c.UpBps += float64(x.UploadSpeed) / n
		c.DownBps += float64(x.DownloadSpeed) / n
		c.Sent += x.BandwidthSent
		c.Received += x.BandwidthReceived
		if x.Error != "" {
			c.Error = x.Error
		}
		c.DurationS = max(c.DurationS, x.ConnectionDuration)
	}
	return c
}

// Connected is whether the VPN protection is on.
func (v VPNClient) Connected() bool { return v.State == "vpn.connection-info.state-connected" }

// Busy is whether the client is between states, so start and stop wait.
func (v VPNClient) Busy() bool {
	return v.Running && !v.Connected()
}

// ServerLabel is the name the pages give the selected server.
func (v VPNClient) ServerLabel() string { return VPNServerLabel(v.Server, v.ServerPK) }

// VPNServerLabel is a server's custom name, else its discovery name, else
// its key.
func VPNServerLabel(s VPNSavedServer, pk string) string {
	switch {
	case s.CustomName != "":
		return s.CustomName
	case s.Name != "" && !strings.EqualFold(s.Name, pk):
		return s.Name
	}
	return pk
}

// SpeedText is a speed in bytes per second in the chosen units.
func (v VPNClient) SpeedText(bps float64) string {
	if v.Units == VPNUnitsBytes {
		return Bytes(uint64(bps)) + "/s"
	}
	return vpnBits(bps*8) + "/s"
}

// VolumeText is a total in bytes in the chosen units.
func (v VPNClient) VolumeText(n uint64) string {
	if v.Units == VPNUnitsBits {
		return vpnBits(float64(n) * 8)
	}
	return Bytes(n)
}

// ChartUnit is the unit ui2.js draws the speed charts in.
func (v VPNClient) ChartUnit() string {
	if v.Units == VPNUnitsBytes {
		return "B/s"
	}
	return "bit/s"
}

// chartSpeed is a speed as the chart sample for ChartUnit.
func (v VPNClient) chartSpeed(bps float64) string {
	if v.Units != VPNUnitsBytes {
		bps *= 8
	}
	return strconv.FormatFloat(bps, 'f', 0, 64)
}

func vpnBits(b float64) string {
	u := []string{"bit", "kbit", "Mbit", "Gbit", "Tbit"}
	i := 0
	for b >= 1000 && i < len(u)-1 {
		b /= 1000
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", b, u[i])
	}
	return fmt.Sprintf("%.1f %s", b, u[i])
}

// LatencyText is a latency the way the Angular pages print it.
func LatencyText(ms float64) string {
	if ms >= 1000 {
		return strconv.FormatFloat(ms/1000, 'f', 1, 64) + " s"
	}
	return strconv.FormatFloat(ms, 'f', 0, 64) + " ms"
}

// DurationText is a connection time as h:mm:ss.
func DurationText(s int64) string {
	d := time.Duration(s) * time.Second
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

// VPNServerRow is one row of a server list.
type VPNServerRow struct {
	VPNSavedServer
	Current bool
}

// Label is the row's name.
func (r VPNServerRow) Label() string { return VPNServerLabel(r.VPNSavedServer, r.PK) }

// VPNServerList is the servers page.
type VPNServerList struct {
	PK      string
	List    string
	Rows    []VPNServerRow
	Pager   Pager
	Running bool
	Current string
	Err     string
	// OOB draws the rows as an out of band swap.
	OOB bool
}

// VPNServerListOf is the list asked for: the public servers of the service
// discovery less the blocked ones, or one of the saved lists, filtered by q
// and sorted by name, the history by last use.
func VPNServerListOf(pk, list string, public []ServerRow, saved VPNSaved, current string, q ListQuery) VPNServerList {
	if !slices.Contains(VPNServerLists, list) {
		list = "public"
	}
	l := VPNServerList{PK: pk, List: list, Current: current}
	var rows []VPNServerRow
	add := func(s VPNSavedServer) {
		r := VPNServerRow{VPNSavedServer: s, Current: strings.EqualFold(s.PK, current)}
		if q.Match(r.PK, r.Label(), r.CountryCode, r.Location, r.Note, r.PersonalNote) {
			rows = append(rows, r)
		}
	}
	switch list {
	case "public":
		for _, p := range public {
			s, ok := saved.Find(p.PK)
			if ok && s.Flag == VPNFlagBlocked {
				continue
			}
			if !ok {
				s = VPNSavedServer{PK: p.PK, Flag: VPNFlagNone}
			}
			if p.Country != "" {
				s.CountryCode = p.Country
			}
			add(s)
		}
	default:
		for _, s := range saved.Servers {
			if (list == "history" && s.InHistory) || (list == "favorites" && s.Flag == VPNFlagFavorite) ||
				(list == "blocked" && s.Flag == VPNFlagBlocked) {
				add(s)
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if list == "history" {
			return rows[i].LastUsed > rows[j].LastUsed
		}
		if rows[i].CountryCode != rows[j].CountryCode {
			return rows[i].CountryCode < rows[j].CountryCode
		}
		return strings.ToLower(rows[i].Label()) < strings.ToLower(rows[j].Label())
	})
	l.Rows, l.Pager = Paginate(rows, q, ListPageSize)
	return l
}

// emptyKey is the message for an empty list.
func (l VPNServerList) emptyKey() string {
	if l.Pager.Q != "" {
		return "vpn.server-list.empty-with-filter"
	}
	switch l.List {
	case "history":
		return "vpn.server-list.empty-history"
	case "favorites":
		return "vpn.server-list.empty-favorites"
	case "blocked":
		return "vpn.server-list.empty-blocked"
	}
	return "vpn.server-list.empty-discovery"
}

// vpnLastUsed prints a history date.
func vpnLastUsed(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}

// VPNUnitsKey is the label key of a data units option.
func VPNUnitsKey(u string) string {
	switch u {
	case VPNUnitsBits:
		return "vpn.settings-page.data-units-modal.only-bits"
	case VPNUnitsBytes:
		return "vpn.settings-page.data-units-modal.only-bytes"
	}
	return "vpn.settings-page.data-units-modal.bits-speed-and-bytes-volume"
}
