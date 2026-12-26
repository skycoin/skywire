// Package visorapi pkg/visor/visorapi/hypervisor.go c3-vis-core
package visorapi

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// HVVisorEntry is a summary of a remote visor connected to this hypervisor.
type HVVisorEntry struct {
	PK     cipher.PubKey `json:"pk"`
	Online bool          `json:"online"`
	// State is one of the alerts.State values, the same state the hypervisor
	// alerts on. Empty from an older hypervisor.
	State        string  `json:"state,omitempty"`
	Local        bool    `json:"is_local,omitempty"`
	Version      string  `json:"version,omitempty"`
	BuildTag     string  `json:"build_tag,omitempty"`
	Uptime       float64 `json:"uptime_seconds,omitempty"`
	LocalIP      string  `json:"local_ip,omitempty"`
	PublicIP     string  `json:"public_ip,omitempty"`
	CountryCode  string  `json:"country_code,omitempty"`
	SymmetricNAT bool    `json:"symmetric_nat,omitempty"`
	Transports   int     `json:"transports"`
	// TransportSummaries is the per-transport detail for hvui's node-list Transports column.
	// omitempty keeps the JSON shape for older sub-hypervisors that do not fill it.
	TransportSummaries []*TransportSummary `json:"transport_summaries,omitempty"`
	Apps               int                 `json:"apps"`
	RewardAddress      string              `json:"reward_address,omitempty"`
	ConfigVersion      string              `json:"config_version,omitempty"`
	// ServicesHealth is the remote visor's latest HealthInfo.ServicesHealth, so hvui
	// sub-sections show the right status dot instead of "health unknown".
	ServicesHealth string `json:"services_health,omitempty"`
	// Hostname is the visor's os.Hostname(), the default Label in hvui. Overview.Hostname does
	// not survive the HVVisorEntry round trip.
	Hostname string `json:"hostname,omitempty"`
	Error    string `json:"error,omitempty"`
	// ProxiedVia is the PK of the sub-hypervisor that proxies this visor, set when it was found
	// through one rather than directly.
	ProxiedVia *cipher.PubKey `json:"proxied_via,omitempty"`
	// Load is the visor's load, mem % and disk % for `hv ls --load`, omitempty for older
	// sub-hypervisors.
	Load *LoadStats `json:"load,omitempty"`
	// Hypervisors are those THIS visor is configured to be managed by, as it reports them.
	// omitempty keeps older visors absent rather than empty.
	Hypervisors []cipher.PubKey `json:"hypervisors,omitempty"`
	// The rest feed the node list's DMSG servers and services columns for
	// visors behind a sub-hypervisor. RunningApps holds app names only.
	DMSGServers       []DMSGServerInfo `json:"dmsg_servers,omitempty"`
	RunningApps       []string         `json:"running_apps,omitempty"`
	PublicAutoconnect bool             `json:"public_autoconnect,omitempty"`
	Public            bool             `json:"is_public,omitempty"`
	// LastSeenAt is when the hypervisor last got a summary from this visor.
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

// HVVisorTreeNode is one hypervisor's section, with its chain from the local one and its
// direct visors only. A failing sub-hypervisor sets SubError instead of being dropped.
type HVVisorTreeNode struct {
	HypervisorPK cipher.PubKey   `json:"hypervisor_pk"`
	ViaChain     []cipher.PubKey `json:"via_chain,omitempty"`
	Visors       []HVVisorEntry  `json:"visors"`
	SubError     string          `json:"sub_error,omitempty"`
}

// HVVisorTree is HVListVisorsTree's flat list of sections, local first. A visor connected to
// several hypervisors appears in each, but a sub-hypervisor's section renders once.
type HVVisorTree struct {
	Sections []HVVisorTreeNode `json:"sections"`
}

// VisorHostname is the machine name an attached visor reports.
type VisorHostname struct {
	PK       cipher.PubKey `json:"pk"`
	Hostname string        `json:"hostname"`
}
