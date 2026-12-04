// Package ui2 pkg/visor/ui2/vpnsaved.go c3-vis-core
package ui2

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// The VPN client's saved servers and display settings. The Angular UI keeps
// them in the browser (vpn-saved-data.service.ts), under the keys
// <hypervisor pk>VpnServers, VpnGetIp and VpnDataUnits. ui2 keeps them on the
// hypervisor in the same JSON shape, so VPNSaved.Import can read the Angular
// copy as it is.

// VPN server flags, as ServerFlags in vpn-saved-data.service.ts.
const (
	VPNFlagNone     = "None"
	VPNFlagFavorite = "Favorite"
	VPNFlagBlocked  = "Blocked"
)

// VPN data units, as DataUnits in vpn-saved-data.service.ts.
const (
	VPNUnitsBitsSpeed = "BitsSpeedAndBytesVolume"
	VPNUnitsBytes     = "OnlyBytes"
	VPNUnitsBits      = "OnlyBits"
)

// VPNUnitsAll is the data units in the order the settings page offers them.
var VPNUnitsAll = []string{VPNUnitsBitsSpeed, VPNUnitsBytes, VPNUnitsBits}

// vpnHistoryMax is maxHistoryElements in vpn-saved-data.service.ts.
const vpnHistoryMax = 30

// VPNSavedServer is one saved server, as LocalServerData.
type VPNSavedServer struct {
	PK              string `json:"pk"`
	CountryCode     string `json:"countryCode"`
	Name            string `json:"name"`
	CustomName      string `json:"customName,omitempty"`
	Location        string `json:"location"`
	Note            string `json:"note"`
	PersonalNote    string `json:"personalNote,omitempty"`
	LastUsed        int64  `json:"lastUsed"`
	InHistory       bool   `json:"inHistory"`
	Flag            string `json:"flag"`
	EnteredManually bool   `json:"enteredManually"`
}

// VPNSaved is the saved servers and the two display settings. GetIP is nil
// until set, which means on.
type VPNSaved struct {
	Version   int              `json:"version"`
	Servers   []VPNSavedServer `json:"serverList"`
	GetIP     *bool            `json:"getIp,omitempty"`
	DataUnits string           `json:"dataUnits,omitempty"`
}

// IPLookup is whether the status page looks up the current IP.
func (s VPNSaved) IPLookup() bool { return s.GetIP == nil || *s.GetIP }

// Units is the data units setting, the default when unset.
func (s VPNSaved) Units() string {
	if slices.Contains(VPNUnitsAll, s.DataUnits) {
		return s.DataUnits
	}
	return VPNUnitsBitsSpeed
}

// Find is the saved server with the key pk.
func (s VPNSaved) Find(pk string) (VPNSavedServer, bool) {
	if i := s.index(pk); i >= 0 {
		return s.Servers[i], true
	}
	return VPNSavedServer{}, false
}

func (s VPNSaved) index(pk string) int {
	return slices.IndexFunc(s.Servers, func(x VPNSavedServer) bool { return strings.EqualFold(x.PK, pk) })
}

// edit runs f on the saved server pk, adding it first if needed, then drops
// the servers that no longer hold anything, as cleanServers does.
func (s *VPNSaved) edit(pk string, f func(*VPNSavedServer)) {
	i := s.index(pk)
	if i < 0 {
		s.Servers = append(s.Servers, VPNSavedServer{PK: strings.ToLower(pk), Flag: VPNFlagNone})
		i = len(s.Servers) - 1
	}
	f(&s.Servers[i])
	s.Servers = slices.DeleteFunc(s.Servers, func(x VPNSavedServer) bool {
		return !x.InHistory && (x.Flag == "" || x.Flag == VPNFlagNone) && x.CustomName == "" && x.PersonalNote == ""
	})
	s.Version++
}

// FlagSet marks pk favorite, blocked or neither.
func (s *VPNSaved) FlagSet(pk, flag string) {
	s.edit(pk, func(x *VPNSavedServer) { x.Flag = flag })
}

// NameSet sets pk's custom name.
func (s *VPNSaved) NameSet(pk, name string) {
	s.edit(pk, func(x *VPNSavedServer) { x.CustomName = strings.TrimSpace(name) })
}

// NoteSet sets pk's personal note.
func (s *VPNSaved) NoteSet(pk, note string) {
	s.edit(pk, func(x *VPNSavedServer) { x.PersonalNote = strings.TrimSpace(note) })
}

// ManualAdd records a server entered by hand, as processFromManual.
func (s *VPNSaved) ManualAdd(pk, name, note string) {
	s.edit(pk, func(x *VPNSavedServer) {
		x.EnteredManually = true
		if name = strings.TrimSpace(name); name != "" {
			x.CustomName = name
		}
		if note = strings.TrimSpace(note); note != "" {
			x.PersonalNote = note
		}
	})
}

// HistoryRemove takes pk out of the history.
func (s *VPNSaved) HistoryRemove(pk string) {
	s.edit(pk, func(x *VPNSavedServer) { x.InHistory = false })
}

// HistoryAdd puts pk at the top of the history at nowMS, keeping the last
// vpnHistoryMax servers, as updateHistory.
func (s *VPNSaved) HistoryAdd(pk, country string, nowMS int64) {
	s.edit(pk, func(x *VPNSavedServer) {
		x.InHistory, x.LastUsed = true, nowMS
		if country != "" {
			x.CountryCode = country
		}
	})
	var hist []int
	for i, x := range s.Servers {
		if x.InHistory {
			hist = append(hist, i)
		}
	}
	slices.SortFunc(hist, func(a, b int) int { return cmp.Compare(s.Servers[b].LastUsed, s.Servers[a].LastUsed) })
	if len(hist) > vpnHistoryMax {
		for _, i := range hist[vpnHistoryMax:] {
			s.Servers[i].InHistory = false
		}
		s.edit(pk, func(*VPNSavedServer) {})
	}
}

// Import merges the Angular UI's saved servers into s: servers s does
// not have are added, and for those it has the Angular copy fills what s
// leaves empty. getIP and units are the VpnGetIp and VpnDataUnits values,
// taken only while s has none. It reports whether anything changed.
func (s *VPNSaved) Import(raw, getIP, units string) (bool, error) {
	var in VPNSaved
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &in); err != nil {
			return false, err
		}
	}
	changed := false
	for _, a := range in.Servers {
		if len(a.PK) != 66 {
			continue
		}
		i := s.index(a.PK)
		if i < 0 {
			a.PK = strings.ToLower(a.PK)
			if a.Flag == "" {
				a.Flag = VPNFlagNone
			}
			s.Servers = append(s.Servers, a)
			changed = true
			continue
		}
		x := &s.Servers[i]
		before := *x
		if x.Flag == "" || x.Flag == VPNFlagNone {
			x.Flag = a.Flag
		}
		if x.CustomName == "" {
			x.CustomName = a.CustomName
		}
		if x.PersonalNote == "" {
			x.PersonalNote = a.PersonalNote
		}
		x.InHistory = x.InHistory || a.InHistory
		x.LastUsed = max(x.LastUsed, a.LastUsed)
		x.EnteredManually = x.EnteredManually || a.EnteredManually
		changed = changed || *x != before
	}
	if s.GetIP == nil && (getIP == "true" || getIP == "false") {
		v := getIP == "true"
		s.GetIP, changed = &v, true
	}
	if s.DataUnits == "" && slices.Contains(VPNUnitsAll, units) {
		s.DataUnits, changed = units, true
	}
	if changed {
		s.Version++
	}
	return changed, nil
}
