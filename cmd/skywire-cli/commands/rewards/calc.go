// Package clirewards cmd/skywire-cli/commands/rewards/calc.go c4-vis-cli
package clirewards

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"

	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/fatih/color"
	"github.com/hashicorp/go-version"
	"github.com/oschwald/geoip2-golang/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tidwall/pretty"

	tgbot "github.com/skycoin/skywire/cmd/skywire-cli/commands/rewards/tgbot"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	deprewards "github.com/skycoin/skywire/pkg/deployment/rewards"
	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/geoip"
	"github.com/skycoin/skywire/pkg/logging"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/rewards"
)

const yearlyTotalRewardsPerPool int = 408000

var (
	wDate  time.Time
	h0     bool
	h1     bool
	h2     bool
	grr    bool
	logLvl string
	log    = logging.MustGetLogger("rewards")
	// skycoinNodeURL is the node used to check which xpub addresses were already used.
	skycoinNodeURL     = defaultSkycoinNode()
	xpubIndexPath      = deprewards.XpubIndexFile
	xpubIndex          *deprewards.XpubIndex
	nodeInfoSvc        []byte
	svcPK              string
	svcSurveyPath      string
	saturationExponent float64
	// calcFlags are the bare command's calculation flags.
	calcFlags = rewardOpts{
		utfile:     "ut.txt",
		surveyPath: "log_collecting",
		histDir:    "hist",
		minBW:      defaultMinBandwidth,
	}
)

// rewardOpts is the input of calcRewards, the one reward calculation.
type rewardOpts struct {
	date       string
	utfile     string
	surveyPath string
	histDir    string // bandwidth and transport files are read here, per-pool files written here
	pubkey     string
	yearly     int
	noArch     []string
	arch1      []string
	arch2      []string
	requireTP  bool
	requireBW  bool
	noBWPool   bool
	minBW      uint64
	satExp     float64
	bwSatExp   float64
}

// addCalcFlags registers the calculation flags shared by `rewards` and `rewards run`,
// with o's current values as the defaults.
func addCalcFlags(fs *pflag.FlagSet, o *rewardOpts) {
	o.date = time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	fs.StringVarP(&o.date, "date", "d", o.date, "date for which to calculate reward")
	fs.StringVar(&skycoinNodeURL, "skycoin-node", skycoinNodeURL, "skycoin node API used to find unused xpub reward addresses")
	fs.StringSliceVarP(&o.noArch, "noarch", "n", []string{"null", "wasm"}, "disallowed architectures, comma separated")
	fs.StringSliceVarP(&o.arch1, "a1", "w", archesExcept([]string{"wasm", "amd64", "386"}), "allowed arch, comma separated (with --a2, the architectures that qualify)")
	fs.StringSliceVarP(&o.arch2, "a2", "x", archesExcept([]string{"wasm", "arm64", "arm", "ppc64", "riscv64", "loong64", "mips", "mips64", "mips64le", "mipsle", "ppc64le", "s390x"}), "more allowed arch, comma separated (with --a1, the architectures that qualify)")
	fs.IntVarP(&o.yearly, "year", "y", yearlyTotalRewardsPerPool, "yearly total rewards per pool")
	fs.StringVarP(&o.surveyPath, "lpath", "p", o.surveyPath, "path to the surveys")
	fs.BoolVarP(&o.requireTP, "require-tp", "t", false, "require minimum transports from hist/YYYY-MM-DD_transports.txt (deprecated — TPD-integrated UT data now gates >= 2 transports inherently; this flag is kept only for historical re-runs of dates before the migration)")
	fs.BoolVarP(&o.requireBW, "require-bw", "b", o.requireBW, "pay pool 2 by bandwidth from the day's bandwidth file; without it pool 2 repeats pool 1")
	fs.BoolVar(&o.noBWPool, "no-bw-pool", false, "recovery mode: skip the bandwidth pool and fold its budget into a doubled presence pool, so pool 2 repeats pool 1")
	fs.Uint64VarP(&o.minBW, "min-bw", "B", o.minBW, "minimum bandwidth in bytes to qualify (used with --require-bw)")
	fs.Float64VarP(&o.satExp, "sat-exp", "S", 0.5, "regional saturation exponent (1.0=no derating, 0.5=sqrt, 0=all countries equal)")
	fs.Float64Var(&o.bwSatExp, "bw-sat-exp", 0.5, "bandwidth saturation exponent applied to pool 2 (1.0=strict bytes-proportional, 0.5=sqrt, 0=all senders equal)")
}

// archesExcept is every supported architecture but those in dis.
func archesExcept(dis []string) (res []string) {
	for _, v := range rewards.Architectures {
		if !slices.Contains(dis, v) {
			res = append(res, v)
		}
	}
	return res
}

type nodeinfo struct {
	SkyAddr         string  `json:"skycoin_address"`
	PK              string  `json:"public_key"`
	Arch            string  `json:"go_arch"`
	Interfaces      string  `json:"interfaces"`
	IPAddr          string  `json:"ip_address"`
	UUID            string  `json:"uuid"`
	Share           float64 `json:"reward_share"`
	Reward          float64 `json:"reward_amount"`              // total = PresenceReward + BandwidthReward in bandwidth mode
	PresenceReward  float64 `json:"presence_reward,omitempty"`  // Pool 1 SKY (bandwidth mode only)
	BandwidthReward float64 `json:"bandwidth_reward,omitempty"` // Pool 2 SKY (bandwidth mode only)
	MacAddr         string  `json:"mac_address"`
	SvcConf         bool    `json:"service_conf"`
	HV              string  `json:"hypervisor"`        //NOT the skywire hypervisor ; will be null unless the visor is running on virtual machine
	Reason          string  `json:"ineligible_reason"` //Reason why the visor will not be rewarded
	Bandwidth       uint64  `json:"bandwidth"`         //daily bandwidth in bytes from TPD
	Country         string  `json:"country"`           //country code from GeoIP lookup
	// Machine is the PK that stands for every visor found on the same machine.
	Machine     string   `json:"machine"`
	MachineKeys []string `json:"-"`
}

type rewardData struct {
	SkyAddr string
	Reward  float64
	Shares  float64
}

// surveyData represents the relevant fields parsed from a node-info.json survey file.
type surveyData struct {
	IPAddr  string `json:"ip_address"`
	SkyAddr string `json:"skycoin_address"`
	GOOS    string `json:"go_os"`
	Arch    string `json:"go_arch"`
	UUID    string `json:"uuid"`
	SysInfo struct {
		Node struct {
			Hypervisor string `json:"hypervisor"`
			MachineID  string `json:"machineid"`
		} `json:"node"`
		Product struct {
			Name string `json:"name"`
		} `json:"product"`
		Memory struct {
			Size uint `json:"size"`
		} `json:"memory"`
		Storage []struct {
			Size uint `json:"size"`
		} `json:"storage"`
		Network []struct {
			Name       string `json:"name"`
			MacAddress string `json:"macaddress"`
		} `json:"network"`
	} `json:"zcalusic_sysinfo"`
	IPAddrs []struct {
		IfName  string `json:"ifname"`
		Address string `json:"address"`
	} `json:"ip_addr"`
	Services       json.RawMessage `json:"services"`
	IPProof        *dmsg.IPProof   `json:"ip_proof"`
	SkywireVersion string          `json:"skywire_version"`
	Container      string          `json:"container"`
	BootID         string          `json:"boot_id"`
}

// parseSurvey reads and parses a node-info.json file into structured data.
func parseSurvey(path string) (*surveyData, error) {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return nil, err
	}
	return parseSurveyBytes(data)
}

// parseSurveyBytes parses a node-info.json survey as parseSurvey reads it.
func parseSurveyBytes(data []byte) (*surveyData, error) {
	var s surveyData
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	for _, f := range []*string{&s.IPAddr, &s.SkyAddr, &s.Arch, &s.UUID, &s.SysInfo.Node.Hypervisor} {
		*f = csvSafe(*f)
	}
	return &s, nil
}

// csvSafe drops what would break a row of the reward CSVs or hide an address
// from its checks. Survey fields are reported by the visor itself.
func csvSafe(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ',' {
			return -1
		}
		return r
	}, s))
}

// extractInterfaces returns the interface list string and MAC addresses from a survey.
// Android hides real MACs from apps, so an Android survey is keyed on its machine id,
// which the app derives from ANDROID_ID.
func extractInterfaces(s *surveyData) (ifc string, macs []string) {
	if s.GOOS == "android" {
		if id := s.SysInfo.Node.MachineID; id != "" {
			b, _ := json.Marshal([]map[string]string{{"ifname": "android", "address": id}}) //nolint:errcheck
			return string(b), []string{"android:" + id}
		}
		return "", []string{""}
	}
	// Try ip_addr first (non-loopback)
	type ifcEntry struct {
		Address string `json:"address"`
		IfName  string `json:"ifname"`
	}
	var entries []ifcEntry
	for _, a := range s.IPAddrs {
		if a.IfName != "lo" {
			entries = append(entries, ifcEntry{Address: a.Address, IfName: a.IfName})
			macs = append(macs, a.Address)
		}
	}

	// Fall back to zcalusic sysinfo network
	if len(entries) == 0 {
		for _, n := range s.SysInfo.Network {
			entries = append(entries, ifcEntry{Address: n.MacAddress, IfName: n.Name})
			macs = append(macs, n.MacAddress)
		}
	}

	if len(entries) > 0 {
		b, _ := json.Marshal(entries) //nolint:errcheck
		ifc = string(b)
	}
	if len(macs) == 0 {
		macs = append(macs, "")
	}
	return ifc, macs
}

// checkServiceConfig verifies the survey's service configuration against the expected deployment config.
// Accepts three valid config types:
//   - HTTP-only: dmsg_discovery is http://, no _dmsg fields
//   - DMSG-only: dmsg_discovery is dmsg://, all URLs are dmsg://
//   - Dual (HTTP+DMSG): dmsg_discovery is http://, _dmsg fields also present
//
// Each present field is checked against the expected deployment config.
// Missing optional fields (_dmsg URLs) are not penalized.
func checkServiceConfig(surveyPath string, sConf, dConf []byte) bool {
	// Strip fields not relevant to comparison
	delFields := `del(.stun_servers, .dmsg_servers, .conf_dmsg, .reward_system, .reward_system_dmsg)`
	svcBytes, err := script.File(surveyPath).JQ(`.services | ` + delFields).Bytes()
	if err != nil {
		return false
	}

	confType, _ := script.File(surveyPath).JQ(`.services.dmsg_discovery`).Replace("\"", "").String() //nolint:errcheck
	confType = strings.TrimRight(confType, "\n")

	if strings.HasPrefix(confType, "dmsg://") {
		// DMSG-only config: compare against dConf
		stripped, err := script.Echo(string(dConf)).JQ(delFields).Bytes()
		if err != nil {
			stripped = dConf
		}
		return compareAndPrintDiffs(svcBytes, stripped, true)
	}

	if strings.HasPrefix(confType, "http://") {
		// HTTP or dual config: strip _dmsg and dmsg_servers fields from BOTH sides
		// so that HTTP-only, dual, and expected configs all compare cleanly.
		// The _dmsg fields are validated separately if present.
		httpOnly := `del(.stun_servers, .dmsg_servers, .conf_dmsg, .dmsg_discovery_dmsg, .transport_discovery_dmsg, .address_resolver_dmsg, .route_finder_dmsg, .uptime_tracker_dmsg, .service_discovery_dmsg)`
		surveyHTTP, err := script.File(surveyPath).JQ(`.services | ` + httpOnly).Bytes()
		if err != nil {
			return false
		}
		expectedHTTP, err := script.Echo(string(sConf)).JQ(httpOnly).Bytes()
		if err != nil {
			return false
		}
		httpOK := compareAndPrintDiffs(surveyHTTP, expectedHTTP, true)

		// If survey has _dmsg fields, validate them too (optional — not required for rewards)
		hasDmsgFields, _ := script.File(surveyPath).JQ(`.services.dmsg_discovery_dmsg`).Replace("\"", "").String() //nolint:errcheck
		if strings.TrimSpace(hasDmsgFields) != "" && strings.TrimSpace(hasDmsgFields) != "null" {
			dmsgOnly := `{dmsg_discovery_dmsg, transport_discovery_dmsg, address_resolver_dmsg, route_finder_dmsg, uptime_tracker_dmsg, service_discovery_dmsg}`
			surveyDmsg, _ := script.File(surveyPath).JQ(`.services | ` + dmsgOnly).Bytes() //nolint:errcheck
			expectedDmsg, _ := script.Echo(string(sConf)).JQ(dmsgOnly).Bytes()             //nolint:errcheck
			if len(surveyDmsg) > 0 && len(expectedDmsg) > 0 {
				compareAndPrintDiffs(surveyDmsg, expectedDmsg, false) // log but don't fail on _dmsg mismatch
			}
		}

		return httpOK
	}

	return false
}

// countFrequency counts occurrences of each string in a slice, returning a map.
func countFrequency(values []string) map[string]int {
	counts := make(map[string]int)
	for _, v := range values {
		if v != "" {
			counts[v]++
		}
	}
	return counts
}

// perIPShareLimit returns the per-IP visor reward-share cap in effect
// on the given calc date. Default is 8 (matching rewards/mainnet_rules.md
// "Per IP Limit" section). June 2026 is a one-month exception at 12 —
// see operator announcement 2026-06-03 for the rationale (per-operator
// request to accommodate visor-relocation work blocked by the
// bandwidth-pool issues). The limit auto-reverts to 8 on 2026-07-01
// without any code change required.
func perIPShareLimit(t time.Time) int {
	if t.Year() == 2026 && t.Month() == time.June {
		return 12
	}
	return 8
}

// spentCache holds, per run, whether each single address has sent coins.
var spentCache = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// addressSpent asks the skycoin node whether addr has ever sent coins.
func addressSpent(addr string) (bool, error) {
	spentCache.Lock()
	defer spentCache.Unlock()
	if s, ok := spentCache.m[addr]; ok {
		return s, nil
	}
	e, err := rewardconfig.FetchAddressExposure(&http.Client{Timeout: 30 * time.Second}, skycoinNodeURL, addr)
	if err != nil {
		return false, err
	}
	spentCache.m[addr] = e.Spent
	return e.Spent, nil
}

// checkRewardAddress checks a visor's reward address for the reward day t.
// ineligible is the reason it is not paid. failed means the node could not
// say whether a single address has sent coins, so the calculation must stop.
func checkRewardAddress(addr string, t time.Time) (ineligible, failed error) {
	canonical, xpub, err := rewardconfig.ValidateRewardAddress(addr)
	if err != nil || xpub || t.Before(deprewards.SingleAddressCutoff) {
		return err, nil
	}
	spent, err := addressSpent(canonical)
	if err != nil {
		return nil, fmt.Errorf("check whether reward address %s has sent coins (skycoin node %s): %w", canonical, skycoinNodeURL, err)
	}
	if spent {
		return rewardconfig.ErrAddressSpent, nil
	}
	return nil, nil
}

// rewardAddressError is checkRewardAddress, stopping the calculation when the
// node cannot be asked, rather than paying or leaving out the visor.
func rewardAddressError(addr string, t time.Time) error {
	ineligible, failed := checkRewardAddress(addr, t)
	if failed != nil {
		log.Fatal(failed)
	}
	return ineligible
}

// addressReason is the ineligibility reason for an addrErr from rewardAddressError.
func addressReason(err error) string {
	if errors.Is(err, rewardconfig.ErrAddressSpent) {
		return "Reward address has sent coins"
	}
	return "Invalid Skycoin address"
}

// ipProofMaxAge is how long before the reward day an IP proof may be dated.
// The visor refreshes its survey every 24 h.
const ipProofMaxAge = 48 * time.Hour

// ipProofServerKnown says whether a dmsg server is one of the deployment's.
var ipProofServerKnown = deployment.Prod.KnownDmsgServer

var (
	errIPProofMissing       = errors.New("IP not signed by a dmsg server")
	errIPProofOtherKey      = errors.New("IP proof is for another visor")
	errIPProofUnknownServer = errors.New("IP proof from a non deployment dmsg server")
	errIPProofStale         = errors.New("IP proof too old")
)

// attestedIP returns the IP that a deployment dmsg server signed for visor pk
// no earlier than ipProofMaxAge before reward day t.
func attestedIP(proof *dmsg.IPProof, pk string, t time.Time) (string, error) {
	if proof == nil {
		return "", errIPProofMissing
	}
	claim, err := proof.Verify()
	if err != nil {
		return "", fmt.Errorf("IP proof does not verify: %w", err)
	}
	if claim.Client.Hex() != pk {
		return "", errIPProofOtherKey
	}
	if !ipProofServerKnown(claim.Server) {
		return "", errIPProofUnknownServer
	}
	if claim.Time.Before(t.Add(-ipProofMaxAge)) {
		return "", errIPProofStale
	}
	return claim.IP.String(), nil
}

// surveyIP is the IP a visor is counted at for reward day t: the signed one
// when the proof holds, else the reported one only from versions that do not send a proof.
func surveyIP(s *surveyData, pk string, t time.Time) (string, error) {
	ip, err := attestedIP(s.IPProof, pk, t)
	if err == nil {
		return ip, nil
	}
	if !ipProofRequired(s.SkywireVersion) {
		return s.IPAddr, nil
	}
	return "", err
}

// ipProofAfter is deprewards.IPProofAfterVersion parsed.
var ipProofAfter = version.Must(version.NewVersion(deprewards.IPProofAfterVersion))

// ipProofRequired is whether a survey from visor version v must carry a
// signed IP: a version after IPProofAfterVersion, or one that does not parse.
func ipProofRequired(v string) bool {
	if i := strings.IndexAny(v, "-+ "); i > 0 {
		v = v[:i]
	}
	parsed, err := version.NewVersion(v)
	return err != nil || parsed.GreaterThan(ipProofAfter)
}

// machineKeys are the values a visor shares with every other visor on its
// machine: the MAC it is keyed on, the host kernel's boot id (shared by
// containers on one host), and for Android the device's hardware at its IP,
// since a cloned or re-signed app gets a new ANDROID_ID.
func machineKeys(s *surveyData, ip, mac string) []string {
	keys := []string{"mac:" + mac}
	if s.BootID != "" {
		keys = append(keys, "boot:"+s.BootID)
	}
	if s.GOOS == "android" {
		var storage uint
		for _, d := range s.SysInfo.Storage {
			storage += d.Size
		}
		keys = append(keys, fmt.Sprintf("android-hw:%s|%s|%d|%d", ip, s.SysInfo.Product.Name, s.SysInfo.Memory.Size, storage))
	}
	return keys
}

// machineGroups returns, for each node, the PK of the first node on its
// machine. Nodes sharing any machine key are on one machine.
func machineGroups(nodes []nodeinfo) []string {
	parent := make([]int, len(nodes))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	owner := map[string]int{}
	for i, n := range nodes {
		for _, k := range n.MachineKeys {
			if j, ok := owner[k]; ok {
				a, b := find(i), find(j)
				parent[max(a, b)] = min(a, b)
				continue
			}
			owner[k] = i
		}
	}
	ids := make([]string, len(nodes))
	for i := range nodes {
		ids[i] = nodes[find(i)].PK
	}
	return ids
}

// calcPresenceShare computes a visor's share after the IP cap and the split
// between visors on one machine.
func calcPresenceShare(ni nodeinfo, ipCounts, machineCounts map[string]int) float64 {
	share := 1.0
	limit := perIPShareLimit(wDate)
	if count := ipCounts[ni.IPAddr]; count >= limit {
		share = float64(limit) / float64(count)
	}
	if count := machineCounts[ni.Machine]; count > 1 {
		share /= float64(count)
	}
	return share
}

// bytesPerIP returns the total bandwidth bytes per IP, considering
// only visors whose Bandwidth meets the minBW threshold. Used by the
// per-IP saturation step in pool 2: a visor's effective weight is
// visor.Bandwidth × ipTotal[ip]^(exp-1), which makes the total weight
// contributed by any IP scale as ipTotal^exp regardless of how the
// bandwidth is distributed across visors at that IP. This prevents
// an operator from multiplying their pool 2 share by splitting traffic
// across many PKs at the same IP — and is address-agnostic, so the
// same trick using multiple skycoin addresses fails identically.
func bytesPerIP(nodes []nodeinfo, minBW uint64) map[string]uint64 {
	out := make(map[string]uint64)
	for _, ni := range nodes {
		if ni.Bandwidth > 0 && ni.Bandwidth >= minBW {
			out[ni.IPAddr] += ni.Bandwidth
		}
	}
	return out
}

// pool2Weight returns the effective pool-2 weight of a visor under
// per-IP saturation:
//
//	weight = bytes × ip.total ^ (exp - 1)
//
// Equivalent forms by exponent:
//
//	exp = 1.0 → bytes (strict bytes-proportional; per-IP form
//	            collapses since ip.total^0 = 1)
//	exp = 0.5 → bytes / sqrt(ip.total)   (default; per-IP sqrt)
//	exp = 0.0 → bytes / ip.total         (each IP contributes equal
//	            total weight, divided proportionally by byte share)
//
// The per-IP form means an IP sending N bytes always contributes N^exp
// to the network total weight, regardless of how N is partitioned
// across visors at that IP. Splitting a single big-bandwidth visor
// into many small ones at the same IP no longer multiplies the
// operator's pool 2 share. See bytesPerIP for the rationale.
func pool2Weight(bytes, ipTotal uint64, exp float64) float64 {
	if bytes == 0 || ipTotal == 0 {
		return 0
	}
	return float64(bytes) * math.Pow(float64(ipTotal), exp-1.0)
}

// applyRegionalSaturation scales each visor's share by a per-country
// density factor unique_ips_country^(exponent - 1). This is a per-visor
// multiplier, not a country-pot allocation: a country's total reward
// grows linearly with the number of visors (subject to the per-IP cap
// already enforced in calcPresenceShare), so adding visors at an existing
// IP within the cap no longer dilutes existing visors' rewards. The
// renormalization back to the daily pool happens in computePoolRewards.
//
// Exponent semantics match the prior implementation:
//
//	exponent = 1.0  → scale = 1 everywhere (no derating)
//	exponent = 0.5  → scale = 1/sqrt(N) (default, sqrt-style saturation)
//	exponent = 0.0  → scale = 1/N (every country's total reward equal,
//	                  regardless of how many IPs or visors)
//
// Earlier versions of this function computed a country pot from
// N^exponent and split it equally across the country's visors, which
// froze each country's total at the single-visor amount and penalized
// the 2nd-Nth visor at any IP — undoing the per-IP capacity that the
// per-IP cap was supposed to grant. The new formulation preserves the
// per-IP visor capacity from calcPresenceShare while still discounting
// dense-IP countries on a per-visor basis.
func applyRegionalSaturation(nodes []nodeinfo, exponent float64) {
	if exponent >= 1.0 || len(nodes) == 0 {
		return
	}

	countryIPs := make(map[string]map[string]struct{})
	for _, ni := range nodes {
		c := ni.Country
		if c == "" {
			c = unknownCountry
		}
		if countryIPs[c] == nil {
			countryIPs[c] = make(map[string]struct{})
		}
		countryIPs[c][ni.IPAddr] = struct{}{}
	}

	countryScale := make(map[string]float64)
	for c, ips := range countryIPs {
		countryScale[c] = math.Pow(float64(len(ips)), exponent-1.0)
	}

	for i := range nodes {
		c := nodes[i].Country
		if c == "" {
			c = unknownCountry
		}
		if scale, ok := countryScale[c]; ok {
			nodes[i].Share *= scale
		}
	}
}

// computePoolShares computes shares and rewards for a pool of nodes.
func computePoolShares(nodes []nodeinfo, ipCounts, machineCounts map[string]int) {
	for i, ni := range nodes {
		nodes[i].Share = calcPresenceShare(ni, ipCounts, machineCounts)
	}
	applyRegionalSaturation(nodes, saturationExponent)
}

// computePoolRewards assigns reward amounts based on shares and the daily pool reward.
func computePoolRewards(nodes []nodeinfo, dayReward float64) float64 {
	total := 0.0
	for _, ni := range nodes {
		total += ni.Share
	}
	if total > 0 {
		for i := range nodes {
			nodes[i].Reward = nodes[i].Share * dayReward / total
		}
	}
	return total
}

// sumRewardsByAddress aggregates rewards per skycoin address, sorted descending.
func sumRewardsByAddress(nodes []nodeinfo) []rewardData {
	sums := make(map[string]float64)
	for _, ni := range nodes {
		sums[ni.SkyAddr] += ni.Reward
	}
	var result []rewardData
	for addr, reward := range sums {
		result = append(result, rewardData{SkyAddr: addr, Reward: reward})
	}
	slices.SortFunc(result, func(a, b rewardData) int {
		return cmp.Or(cmp.Compare(b.Reward, a.Reward), cmp.Compare(a.SkyAddr, b.SkyAddr))
	})
	return result
}

// aggregateBy collapses per-visor rewards to per-skycoin-address totals
// using the supplied field selector, then sorts descending by amount.
// Zero-reward addresses are dropped so the resulting list contains only
// addresses with a real share of the selected pool.
func aggregateBy(nodes []nodeinfo, field func(nodeinfo) float64) []rewardData {
	sums := make(map[string]float64)
	for _, ni := range nodes {
		sums[ni.SkyAddr] += field(ni)
	}
	result := make([]rewardData, 0, len(sums))
	for addr, reward := range sums {
		if reward == 0 {
			continue
		}
		result = append(result, rewardData{SkyAddr: addr, Reward: reward})
	}
	slices.SortFunc(result, func(a, b rewardData) int {
		return cmp.Or(cmp.Compare(b.Reward, a.Reward), cmp.Compare(a.SkyAddr, b.SkyAddr))
	})
	return result
}

// writePerPoolFiles emits four per-pool detail files into histDir:
//
//	{wdate}_pool1_shares.csv     — every qualifying visor with its
//	                               presence share + Pool 1 SKY.
//	{wdate}_pool2_shares.csv     — only visors whose bandwidth cleared
//	                               minBW, with bytes, effective weight
//	                               (bytes × ip.total^(exp-1)), and
//	                               Pool 2 SKY.
//	{wdate}_pool1_rewardtxn0.csv — Pool 1 amounts aggregated by skycoin
//	                               address (sorted descending).
//	{wdate}_pool2_rewardtxn0.csv — Pool 2 amounts aggregated by skycoin
//	                               address (sorted descending). Only
//	                               addresses with non-zero Pool 2 reward.
//
// Writes are atomic (tmp + rename) at mode 0600 so a partial write
// can't leave a corrupted file for the rewards UI to read. The existing
// combined _shares.csv and _rewardtxn0.csv files are not touched here —
// the broadcast pipeline (which reads _rewardtxn0.csv) is unaffected.
func writePerPoolFiles(histDir, wdate string, nodes []nodeinfo, bwExp float64, minBW uint64) error {
	write := func(name string, fn func(io.Writer) error) error {
		return writeAtomic(filepath.Join(histDir, wdate+"_"+name), 0600, fn)
	}

	// pool1_shares.csv — every qualifying visor.
	if err := write("pool1_shares.csv", func(w io.Writer) error {
		if _, err := fmt.Fprintln(w, "Skycoin Address, Skywire Public Key, Presence Share, Pool 1 SKY, IP, Architecture, UUID, Interfaces, Country, XPub"); err != nil {
			return err
		}
		for _, ni := range nodes {
			resolved := resolveRewardAddress(ni.SkyAddr, wdate)
			xpub := ""
			if strings.HasPrefix(ni.SkyAddr, "xpub") {
				xpub = ni.SkyAddr
			}
			if _, err := fmt.Fprintf(w, "%s, %s, %.6f, %.6f, %s, %s, %s, %s, %s, %s \n",
				resolved, ni.PK, ni.Share, ni.PresenceReward,
				ni.IPAddr, ni.Arch, ni.UUID, ni.Interfaces, ni.Country, xpub); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("pool1_shares.csv: %w", err)
	}

	// pool2_shares.csv — senders only (Bandwidth > 0). minBW=0 with
	// the existing ">= threshold" gate would include every visor
	// (including zero-bandwidth rows with 0 SKY), bloating the file
	// with rows that have nothing to report. When --no-bw-pool is
	// set this file will be header-only; intentional so consumers
	// can rely on the file's presence rather than condition on the
	// mode flag.
	//
	// The Pool 2 Weight column is the visor's *effective* weight
	// under per-IP saturation: bytes × ip.total^(exp-1). It collapses
	// to the historical bytes^exp at exp=1.0, and at exp=0.5 becomes
	// bytes / sqrt(ip.total). Auditors can verify Pool 2 SKY = Weight
	// × rate, where rate is reported in stats.txt.
	ipBytesFile := bytesPerIP(nodes, minBW)
	if err := write("pool2_shares.csv", func(w io.Writer) error {
		if _, err := fmt.Fprintln(w, "Skycoin Address, Skywire Public Key, Bandwidth (bytes), Pool 2 Weight, Pool 2 SKY, IP, Architecture, UUID, Interfaces, Country, XPub"); err != nil {
			return err
		}
		for _, ni := range nodes {
			if ni.Bandwidth == 0 || ni.Bandwidth < minBW {
				continue
			}
			resolved := resolveRewardAddress(ni.SkyAddr, wdate)
			xpub := ""
			if strings.HasPrefix(ni.SkyAddr, "xpub") {
				xpub = ni.SkyAddr
			}
			weight := pool2Weight(ni.Bandwidth, ipBytesFile[ni.IPAddr], bwExp)
			if _, err := fmt.Fprintf(w, "%s, %s, %d, %.6f, %.6f, %s, %s, %s, %s, %s, %s \n",
				resolved, ni.PK, ni.Bandwidth, weight, ni.BandwidthReward,
				ni.IPAddr, ni.Arch, ni.UUID, ni.Interfaces, ni.Country, xpub); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("pool2_shares.csv: %w", err)
	}

	// pool1_rewardtxn0.csv — aggregated by address.
	if err := write("pool1_rewardtxn0.csv", func(w io.Writer) error {
		if _, err := fmt.Fprintln(w, "Skycoin Address, Pool 1 Reward Amount"); err != nil {
			return err
		}
		for _, a := range aggregateBy(nodes, func(ni nodeinfo) float64 { return ni.PresenceReward }) {
			if _, err := fmt.Fprintf(w, "%s, %.6f\n", resolveRewardAddress(a.SkyAddr, wdate), a.Reward); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("pool1_rewardtxn0.csv: %w", err)
	}

	// pool2_rewardtxn0.csv — aggregated by address, only non-zero P2.
	if err := write("pool2_rewardtxn0.csv", func(w io.Writer) error {
		if _, err := fmt.Fprintln(w, "Skycoin Address, Pool 2 Reward Amount"); err != nil {
			return err
		}
		for _, a := range aggregateBy(nodes, func(ni nodeinfo) float64 { return ni.BandwidthReward }) {
			if _, err := fmt.Fprintf(w, "%s, %.6f\n", resolveRewardAddress(a.SkyAddr, wdate), a.Reward); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("pool2_rewardtxn0.csv: %w", err)
	}

	return nil
}

// printSaturationStats prints per-country saturation statistics.
func printSaturationStats(w io.Writer, exp float64, nodes []nodeinfo, dayReward, totalShares float64) {
	if exp >= 1.0 {
		return
	}
	fmt.Fprintf(w, "\n--- Regional Saturation Scaling ---\n") //nolint:errcheck
	fmt.Fprintf(w, "saturation exponent: %.2f\n", exp)        //nolint:errcheck

	type countryStat struct {
		code   string
		visors int
		ips    int
		shares float64
	}

	cIPs := make(map[string]map[string]struct{})
	cVisors := make(map[string]int)
	cShares := make(map[string]float64)
	for _, ni := range nodes {
		c := ni.Country
		if c == "" {
			c = unknownCountry
		}
		if cIPs[c] == nil {
			cIPs[c] = make(map[string]struct{})
		}
		cIPs[c][ni.IPAddr] = struct{}{}
		cVisors[c]++
		cShares[c] += ni.Share
	}

	var stats []countryStat
	for c := range cVisors {
		stats = append(stats, countryStat{c, cVisors[c], len(cIPs[c]), cShares[c]})
	}
	slices.SortFunc(stats, func(a, b countryStat) int {
		return cmp.Compare(b.shares, a.shares)
	})

	fmt.Fprintf(w, "%-4s %7s %5s %10s %10s\n", "CC", "Visors", "IPs", "Shares", "SKY/visor") //nolint:errcheck
	for _, cs := range stats {
		sky := cs.shares * dayReward / totalShares
		fmt.Fprintf(w, "%-4s %7d %5d %10.2f %10.2f\n", cs.code, cs.visors, cs.ips, cs.shares, sky/float64(cs.visors)) //nolint:errcheck
	}
}

func init() {
	RootCmd.AddCommand(
		tgbot.RootCmd,
	)
	RootCmd.Flags().SortFlags = false
	RootCmd.Flags().StringVarP(&logLvl, "loglvl", "s", "info", "[ debug | warn | error | fatal | panic | trace ]")
	addCalcFlags(RootCmd.Flags(), &calcFlags)
	RootCmd.Flags().StringVarP(&calcFlags.pubkey, "pk", "k", "", "check reward for pubkey")
	RootCmd.Flags().StringVarP(&calcFlags.utfile, "utfile", "u", calcFlags.utfile, "uptime tracker data file")
	RootCmd.Flags().StringVarP(&calcFlags.histDir, "tp-hist", "T", calcFlags.histDir, "path to transport history directory")
	RootCmd.Flags().BoolVarP(&h0, "h0", "0", false, "hide statistical data")
	RootCmd.Flags().BoolVarP(&h1, "h1", "1", false, "hide survey csv data")
	RootCmd.Flags().BoolVarP(&h2, "h2", "2", false, "hide reward csv data")
	RootCmd.Flags().BoolVarP(&grr, "err", "e", false, "account for non rewarded keys")
}

// RootCmd is the root command for skywire-cli rewards
var RootCmd = &cobra.Command{
	Use:   "rewards",
	Short: "reward-system operator toolchain (calculate & distribute rewards)",
	Long: `
This plural 'rewards' command is the reward-system OPERATOR toolchain that
runs the daily reward distribution: collect surveys/transports/bandwidth,
fetch uptimes, calculate per-visor shares, and serve the metrics UI.

Node operators who only want to set their own reward address or check their
payout history want the singular command instead: 'skywire cli reward'.

The bare 'rewards' command calculates a single day from data already on disk
and prints the sections its -0 -1 -2 -e flags select. The 'rewards run'
subcommand performs the whole hourly cycle and writes every section to its
file in hist/, through the same calculation.

Architectures:
` + fmt.Sprintf("%v", append(rewards.Architectures, "null", "all")) + `

`,
	// An unknown word (a subcommand missing from this build) must not start a calculation.
	Args: cobra.NoArgs,
	Run: func(_ *cobra.Command, _ []string) {
		if log == nil {
			log = logging.MustGetLogger("rewards")
		}
		if logLvl != "" {
			if lvl, err := logging.LevelFromString(logLvl); err == nil {
				logging.SetLevel(lvl)
			}
		}
		r := calcRewards(calcFlags)
		w := cmdutil.Stdout()
		if grr {
			_ = writeIneligible(w, r) //nolint:errcheck
			return
		}
		if !h0 {
			_ = writeStats(w, r) //nolint:errcheck
		}
		if !h1 {
			_ = writeShares(w, r) //nolint:errcheck
		}
		if !h0 {
			_ = writeTotal(w, r) //nolint:errcheck
		}
		if !h2 {
			_ = writeRewardTxn(w, r) //nolint:errcheck
		}
		// Per-visor inspection with -k is not a distribution, so it leaves the per-pool files alone.
		if calcFlags.pubkey == "" {
			if err := writePerPoolFiles(calcFlags.histDir, r.date, r.eligible, r.bwSatExp, r.minBW); err != nil {
				log.Warnf("Failed to write per-pool detail files: %v", err)
			}
		}
	},
}

// rewardResult is one day's calculation, enough to render every output.
type rewardResult struct {
	date                string
	daysThisMonth       int
	daysThisYear        int
	monthReward         float64
	dayReward           float64
	presenceBudget      float64
	noBWPool            bool
	bwSkipReason        string // why pool 2 repeats pool 1, for stats.txt
	eligible            []nodeinfo
	ineligible          []nodeinfo
	ipCounts            map[string]int
	machineCounts       map[string]int
	uuidCounts          map[string]int
	totalPresenceShares float64
	totalBWShares       float64
	bwPoolCount         int
	ipBytes             map[string]uint64
	pool1Sum            float64
	pool2Sum            float64
	minBW               uint64
	satExp              float64
	bwSatExp            float64
}

// calcRewards is the reward calculation for one day. It stops the process on
// bad input, as the bare command always has.
func calcRewards(o rewardOpts) *rewardResult {
	var err error
	saturationExponent = o.satExp
	noBWPool, bwSkipReason := o.noBWPool, ""
	requireTransports := o.requireTP
	wdate := o.date

	sConf, err := script.Echo(string(deployment.ServicesJSON)).JQ(`.prod  | del(.stun_servers)`).Bytes()
	if err != nil {
		log.Fatal("error parsing json with jq:\n", err)
	}
	dConf, err := script.Echo(string(deployment.ServicesJSON)).JQ(`.prod`).Bytes()
	if err != nil {
		log.Fatal("error parsing json with jq:\n", err)
	}

	wDate, err = time.Parse("2006-01-02", wdate)
	if err != nil {
		log.Fatal("Error parsing date:", err)
	}
	minVersion := rewardMinVersion(o.histDir, wDate)
	if minVersion == "" {
		log.Warnf("No skywire release list: the minimum version is not checked for %s", wdate)
	} else {
		log.Infof("Minimum version for %s: %s", wdate, minVersion)
	}
	_, err = os.Stat(o.surveyPath)
	if errors.Is(err, fs.ErrNotExist) {
		log.Fatal("the path to the surveys does not exist\n", err, "\nfetch the surveys with:\n$ skywire-cli log")
	}

	// Initialize GeoIP database for regional saturation scaling
	var geoDB *geoip2.Reader
	if saturationExponent < 1.0 {
		// The shared reader is memory mapped, so the 60 MB database stays out
		// of the heap of a long running serve.
		geoDB, err = geoip.Shared()
		if err != nil {
			log.Warn("Failed to load embedded GeoIP database, disabling regional saturation: ", err)
			saturationExponent = 1.0
		}
	}

	_, err = os.Stat(o.utfile)
	if errors.Is(err, fs.ErrNotExist) {
		log.Fatal("uptime tracker data file not found\n", err, "\nfetch the uptime tracker data with:\n$ skywire-cli ut > ut.txt")
	}

	// Build the architecture allow-list. There is one reward model,
	// presence plus bandwidth, so --a1 and --a2 together name the
	// architectures that qualify; they never split visors into pools.
	disallowedMap := make(map[string]struct{})
	for _, arch := range o.noArch {
		disallowedMap[arch] = struct{}{}
	}
	supportedArchitecturesMap := make(map[string]struct{})
	for _, arch := range rewards.Architectures {
		supportedArchitecturesMap[arch] = struct{}{}
	}
	allowArchMapAll := make(map[string]struct{})
	for _, arch := range append(append([]string{}, o.arch1...), o.arch2...) {
		if _, ok := supportedArchitecturesMap[arch]; !ok {
			log.Fatal("Error: Architecture is not valid: ", arch)
		}
		if _, ok := disallowedMap[arch]; !ok {
			allowArchMapAll[arch] = struct{}{}
		}
	}

	// Without bandwidth data Pool 2 repeats Pool 1: the presence pool
	// gets both budgets. That holds whether -b was left off or the day's
	// bandwidth file turns out to be missing or empty below.
	if !o.requireBW {
		log.Warn("No -b: the bandwidth pool is skipped and Pool 2 repeats Pool 1")
		noBWPool, bwSkipReason = true, "no -b"
	}

	// Load transport requirement data
	transportMap := make(map[string]struct{})
	if requireTransports {
		transportFile := fmt.Sprintf("%s/%s_transports.txt", o.histDir, wdate)
		if data, err := os.ReadFile(transportFile); err == nil { //nolint:gosec
			for line := range strings.SplitSeq(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line != "" {
					transportMap[line] = struct{}{}
				}
			}
			// An exists-but-zero-non-blank-lines file is almost always
			// upstream data unavailability (transient TPD/CXO outage
			// at tp-collect time), not a genuine network-wide "nobody
			// qualifies" — a real zero would itself indicate a
			// catastrophic network event worth halting on, not
			// silently zeroing reward eligibility. Mirror the
			// file-absent path: skip the requirement and warn loudly
			// so an operator notices.
			if len(transportMap) == 0 {
				log.Warnf("Transport file %s exists but contains zero qualifying visors. "+
					"Treating as upstream data unavailability (likely transient TPD/CXO outage at tp-collect time) "+
					"and skipping the transport requirement for this calc. "+
					"If unexpected, verify tp-collect succeeded and the TPD per-key-stats endpoint is healthy "+
					"— a genuine zero would indicate a network-wide failure.", transportFile)
				requireTransports = false
			} else {
				log.Infof("Loaded %d visors with sufficient transports from %s", len(transportMap), transportFile)
			}
		} else {
			log.Warnf("Transport file not found: %s (transport requirement will be skipped)", transportFile)
			requireTransports = false
		}
	}
	// Only transports the visor at the other end also reported count, so a
	// visor cannot meet the requirement by registering transports alone.
	confirmedFile := transportsConfirmedPath(o.histDir, wdate)
	confirmedMap := transportsConfirmedRead(confirmedFile)
	if len(confirmedMap) == 0 {
		log.Warnf("Confirmed transport file %s missing or empty: skipping the confirmed transport requirement", confirmedFile)
		confirmedMap = nil
	} else {
		log.Infof("Loaded %d visors with confirmed transports from %s", len(confirmedMap), confirmedFile)
	}

	// Load bandwidth data. Prefer v2 (per-transport sender-side
	// totals) so we can credit each visor only for bytes it actually
	// sent, and only on transports where the counterparty is also
	// reward-eligible. Old v1 files (bare {pk:bytes} map) still
	// parse — they're aggregated, full sent+recv, and credited to
	// BOTH edges with no counterparty filter, matching the
	// pre-v2 behavior so historical rerun stays bit-exact.
	bandwidthMap := make(map[string]uint64)
	var bwTransports []TransportBW // populated only for v2
	if !noBWPool {
		bwFile := fmt.Sprintf("%s/%s_bandwidth.json", o.histDir, wdate)
		data, readErr := os.ReadFile(bwFile) //nolint:gosec
		switch {
		case readErr != nil:
			log.Warnf("Bandwidth file not found: %s (Pool 2 repeats Pool 1)", bwFile)
			noBWPool, bwSkipReason = true, "bandwidth file not found"
		default:
			var v2 BandwidthData
			var v3 tpdstore.VisorBWDay
			if err := json.Unmarshal(data, &v3); err == nil && v3.Version == tpdstore.VisorBWVersion {
				// v3: TPD's settled per-visor day, same-network
				// transports already left out. Each visor is paid for
				// what it sent over every transport type but dmsg: a dmsg
				// transport rides a dmsg server's bandwidth, not the
				// visor's own.
				for pk, byType := range v3.Visors {
					for typ, n := range byType {
						if typ != string(tptypes.DMSG) {
							bandwidthMap[pk] += n
						}
					}
				}
				if len(bandwidthMap) == 0 {
					log.Warnf("Bandwidth file %s parsed as v3 but contains zero visors: Pool 2 repeats Pool 1.", bwFile)
					noBWPool, bwSkipReason = true, "bandwidth file has no visors"
				} else {
					log.Infof("Loaded v3 bandwidth data for %d visors from %s (%d of %d transports left out as same-network)",
						len(bandwidthMap), bwFile, v3.SameNetworkExcluded, v3.Transports)
				}
			} else if err := json.Unmarshal(data, &v2); err == nil && v2.Version >= BandwidthDataVersion {
				bwTransports = v2.Transports
				if len(bwTransports) == 0 {
					// Same defensive logic as transports.txt: empty but
					// present means upstream data unavailability, not
					// "no transport had bandwidth". Skip pool 2 + warn.
					log.Warnf("Bandwidth file %s parsed as v2 but contains zero transports. "+
						"Treating as upstream data unavailability: Pool 2 repeats Pool 1. "+
						"Verify bw-collect succeeded and the TPD /metrics endpoint is healthy.", bwFile)
					noBWPool, bwSkipReason = true, "bandwidth file has no transports"
				} else {
					log.Infof("Loaded v2 bandwidth data: %d transports from %s", len(bwTransports), bwFile)
				}
			} else if err := json.Unmarshal(data, &bandwidthMap); err == nil {
				if len(bandwidthMap) == 0 {
					log.Warnf("Bandwidth file %s parsed as v1 but contains zero visors. "+
						"Treating as upstream data unavailability: Pool 2 repeats Pool 1.", bwFile)
					noBWPool, bwSkipReason = true, "bandwidth file has no visors"
				} else {
					log.Infof("Loaded v1 bandwidth data for %d visors from %s (legacy aggregated format — no counterparty eligibility filter)", len(bandwidthMap), bwFile)
				}
			} else {
				log.Warnf("Failed to parse bandwidth file %s: %v (Pool 2 repeats Pool 1)", bwFile, err)
				noBWPool, bwSkipReason = true, "bandwidth file unreadable"
			}
		}
	}

	// Get public keys that met uptime requirement
	res, belowUptime, err := uptimeKeys(o.utfile, strings.TrimRight(wdate, "\n"))
	if err != nil {
		log.Fatal("Failed to read uptime file " + o.utfile + ": " + err.Error())
	}
	if o.pubkey != "" {
		keep := func(pk string) bool { return strings.Contains(pk, o.pubkey) }
		res = slices.DeleteFunc(res, func(pk string) bool { return !keep(pk) })
		belowUptime = slices.DeleteFunc(belowUptime, func(pk string) bool { return !keep(pk) })
		if len(res) == 0 {
			log.Fatal("Specified key " + o.pubkey + "\n did not achieve minimum uptime on " + wdate + " !")
		}
	} else if len(res) == 0 {
		log.Fatal("No keys achieved minimum uptime on " + wdate + " !")
	}

	// Collect eligible nodes by parsing surveys
	var nodesInfos1 []nodeinfo // every eligible visor: presence, and bandwidth when there is data
	var grrInfos []nodeinfo    // ineligible nodes (for error reporting)
	for _, pk := range belowUptime {
		grrInfos = append(grrInfos, nodeinfo{PK: pk, Reason: uptimeBelowReason})
	}

	for _, pk := range res {
		surveyPath := fmt.Sprintf("%s/%s/node-info.json", o.surveyPath, pk)
		survey, parseErr := parseSurvey(surveyPath)
		if parseErr != nil {
			log.Debug(parseErr.Error())
			// Met uptime but no usable survey — record it as ineligible with a
			// reason instead of a silent drop, so a survey-collection gap surfaces
			// in the ineligible report rather than an invisible dash.
			grrInfos = append(grrInfos, nodeinfo{PK: pk, Reason: "survey not found"})
			continue
		}

		svcconf := checkServiceConfig(surveyPath, sConf, dConf)
		ifc, macs := extractInterfaces(survey)

		ip, ipErr := surveyIP(survey, pk, wDate)
		sky := survey.SkyAddr
		arch := survey.Arch
		hv := survey.SysInfo.Node.Hypervisor
		if hv == "" {
			hv = "null"
		}
		uu := survey.UUID

		addrErr := rewardAddressError(sky, wDate)

		_, inTransports := transportMap[pk]
		_, transportsConfirmed := confirmedMap[pk]
		transportsConfirmed = transportsConfirmed || confirmedMap == nil
		meetsTransportReq := (!requireTransports || inTransports) && transportsConfirmed
		visorBW := bandwidthMap[pk]

		_, archAllowed := allowArchMapAll[arch]

		ni := nodeinfo{
			IPAddr:      ip,
			SkyAddr:     sky,
			PK:          pk,
			Arch:        arch,
			Interfaces:  ifc,
			MacAddr:     macs[0],
			MachineKeys: machineKeys(survey, ip, macs[0]),
			UUID:        uu,
			SvcConf:     svcconf,
			HV:          hv,
			Bandwidth:   visorBW,
		}

		versionLow := minVersion != "" && deprewards.VersionBelow(survey.SkywireVersion, minVersion)
		baseEligible := archAllowed && !versionLow && ipErr == nil && strings.Count(ip, ".") == 3 && uu != "" && ifc != "" && len(macs) > 0 && macs[0] != "" && hv == "null" && addrErr == nil && meetsTransportReq

		if !baseEligible {
			ni.Reason = func() string {
				switch {
				case versionLow:
					return "Version below " + minVersion
				case !archAllowed:
					return "Architecture not allowed: " + arch
				case ipErr != nil:
					return ipErr.Error()
				case strings.Count(ip, ".") != 3:
					return "No valid IP address"
				case uu == "":
					return "No UUID"
				case ifc == "":
					return "No network interface"
				case len(macs) == 0 || macs[0] == "":
					return "No MAC address"
				case hv != "null":
					return hv
				case addrErr != nil:
					return addressReason(addrErr)
				case requireTransports && !inTransports:
					return "No transports"
				case !meetsTransportReq:
					return "Transports not confirmed by peers"
				default:
					return "Unknown reason"
				}
			}()
			grrInfos = append(grrInfos, ni)
			continue
		}

		// GeoIP country lookup
		if geoDB != nil {
			if geoRes, geoErr := geoip.Lookup(geoDB, ip); geoErr == nil && geoRes.CountryCode != "" {
				ni.Country = geoRes.CountryCode
			} else {
				ni.Country = unknownCountry
			}
		}

		nodesInfos1 = append(nodesInfos1, ni)
	}

	// v2 bandwidth: aggregate per-edge sent bytes for any edge that
	// itself passed the pool 1 eligibility check (valid survey,
	// allowed arch, valid skyaddr, non-hypervisor, met transport
	// requirement, met uptime). Each edge is evaluated independently
	// — counterparty eligibility is irrelevant under sender-pays,
	// because credit only ever flows to the sender. If A is eligible
	// and sends to B (ineligible), A still earns SentA; B was never
	// going to receive a share regardless. The bandwidthMap was
	// empty during the eligibility loop in this path, so initial
	// ni.Bandwidth=0 for everyone — we re-assign from the filtered
	// aggregation here.
	if bwTransports != nil {
		eligibleSet := make(map[string]struct{}, len(nodesInfos1))
		for _, ni := range nodesInfos1 {
			eligibleSet[ni.PK] = struct{}{}
		}
		var creditedEdges int
		for _, tp := range bwTransports {
			if _, ok := eligibleSet[tp.A]; ok {
				bandwidthMap[tp.A] += tp.SentA
				creditedEdges++
			}
			if _, ok := eligibleSet[tp.B]; ok {
				bandwidthMap[tp.B] += tp.SentB
				creditedEdges++
			}
		}
		for i := range nodesInfos1 {
			nodesInfos1[i].Bandwidth = bandwidthMap[nodesInfos1[i].PK]
		}
		log.Infof("v2 bandwidth filter: %d eligible sender-side credits applied across %d transports",
			creditedEdges, len(bwTransports))
	}

	// Calculate daily reward amount
	daysThisMonth := time.Date(wDate.Year(), wDate.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	daysThisYear := int(time.Date(wDate.Year(), 12, 31, 23, 59, 59, 999999999, time.UTC).Sub(time.Date(wDate.Year(), 1, 1, 0, 0, 0, 0, time.UTC)).Hours()) / 24
	monthReward := (float64(o.yearly) / float64(daysThisYear)) * float64(daysThisMonth)
	dayReward := monthReward / float64(daysThisMonth)
	wdate = strings.ReplaceAll(wdate, " ", "0")

	// Build dedup counts from all eligible visors
	allEligible := nodesInfos1
	allIPs := make([]string, 0, len(allEligible))
	for i, id := range machineGroups(allEligible) {
		allEligible[i].Machine = id
	}
	allMachines := make([]string, 0, len(allEligible))
	allUUIDs := make([]string, 0, len(allEligible))
	for _, ni := range allEligible {
		allIPs = append(allIPs, ni.IPAddr)
		allMachines = append(allMachines, ni.Machine)
		allUUIDs = append(allUUIDs, ni.UUID)
	}
	ipCounts := countFrequency(allIPs)
	machineCounts := countFrequency(allMachines)
	uuidCounts := countFrequency(allUUIDs)

	// ==================== TWO-POOL MODEL ====================
	// Pool 1: Presence — equal shares with IP/machine dedup + regional saturation
	// Pool 2: Bandwidth — proportional to bandwidth bytes
	//
	// With --no-bw-pool, pool 2 is skipped and its budget folds
	// into pool 1: presence is computed once against 2×dayReward.
	// This is the recovery lever for days where bw-collect data
	// is missing or corrupt — IP/machine dedup and regional
	// saturation still apply to the full 2-pool budget.

	presenceBudget := dayReward
	if noBWPool {
		presenceBudget = 2 * dayReward
	}

	computePoolShares(nodesInfos1, ipCounts, machineCounts)
	totalPresenceShares := computePoolRewards(nodesInfos1, presenceBudget)
	// Snapshot pool 1 reward per visor BEFORE pool 2 is added, so the
	// per-pool CSVs and stats lines can recover the split.
	for i := range nodesInfos1 {
		nodesInfos1[i].PresenceReward = nodesInfos1[i].Reward
	}

	// Bandwidth pool: add proportional bandwidth reward on top,
	// dampened by --bw-sat-exp under per-IP saturation. A
	// visor's effective weight is bytes × ip.total^(exp-1):
	//
	//   exp = 1.0 → bytes (strict bytes-proportional)
	//   exp = 0.5 → bytes / sqrt(ip.total) (default; per-IP sqrt)
	//   exp = 0.0 → bytes / ip.total (each IP contributes equal
	//               total weight, divided proportionally by
	//               byte share)
	//
	// The per-IP grouping closes the splitting bonus that the
	// previous sum-of-sqrt-per-visor formula opened: under the
	// old form an operator could 5× their pool 2 share by
	// re-pointing one fat visor's traffic onto 37 PKs at the
	// same IP, since sqrt is concave. With per-IP saturation
	// the IP contributes ip.total^exp regardless of partition,
	// so PK multiplication at one IP no longer pays. The same
	// invariant holds across skycoin addresses — the per-IP
	// total is address-agnostic.
	ipBytes := bytesPerIP(nodesInfos1, o.minBW)
	var totalBWShares float64
	var bwPoolCount int
	if !noBWPool {
		for _, ni := range nodesInfos1 {
			if ni.Bandwidth >= o.minBW {
				totalBWShares += pool2Weight(ni.Bandwidth, ipBytes[ni.IPAddr], o.bwSatExp)
				bwPoolCount++
			}
		}
		if totalBWShares > 0 {
			for i := range nodesInfos1 {
				if nodesInfos1[i].Bandwidth >= o.minBW {
					weight := pool2Weight(nodesInfos1[i].Bandwidth, ipBytes[nodesInfos1[i].IPAddr], o.bwSatExp)
					bw := weight * dayReward / totalBWShares
					nodesInfos1[i].BandwidthReward = bw
					nodesInfos1[i].Reward += bw
				}
			}
		}
	}

	// Sum the two pools for the stats block. By construction
	// pool1Sum ≈ presenceBudget and pool2Sum ≈ dayReward (or 0
	// when noBWPool), but reporting the actual sums catches any
	// future drift in the share-aggregation math.
	var pool1Sum, pool2Sum float64
	for _, ni := range nodesInfos1 {
		pool1Sum += ni.PresenceReward
		pool2Sum += ni.BandwidthReward
	}

	return &rewardResult{
		date:                wdate,
		daysThisMonth:       daysThisMonth,
		daysThisYear:        daysThisYear,
		monthReward:         monthReward,
		dayReward:           dayReward,
		presenceBudget:      presenceBudget,
		noBWPool:            noBWPool,
		bwSkipReason:        bwSkipReason,
		eligible:            nodesInfos1,
		ineligible:          grrInfos,
		ipCounts:            ipCounts,
		machineCounts:       machineCounts,
		uuidCounts:          uuidCounts,
		totalPresenceShares: totalPresenceShares,
		totalBWShares:       totalBWShares,
		bwPoolCount:         bwPoolCount,
		ipBytes:             ipBytes,
		pool1Sum:            pool1Sum,
		pool2Sum:            pool2Sum,
		minBW:               o.minBW,
		satExp:              saturationExponent,
		bwSatExp:            o.bwSatExp,
	}
}

// writeIneligible is the -e output, hist/<date>_ineligible.csv.
func writeIneligible(w io.Writer, r *rewardResult) error {
	for _, ni := range r.ineligible {
		if _, err := fmt.Fprintf(w, "%s, %s, %s, %.6f, %.6f, %s, %s, %s, %s \n", ni.SkyAddr, ni.PK, ni.Reason, ni.Share, ni.Reward, ni.IPAddr, ni.Arch, ni.UUID, ni.Interfaces); err != nil {
			return err
		}
	}
	return nil
}

// writeStats is the statistics block the bare command prints unless -0.
func writeStats(w io.Writer, r *rewardResult) error {
	p := func(format string, a ...any) { fmt.Fprintf(w, format, a...) } //nolint:errcheck
	p("date: %s\n", r.date)
	p("days this month: %d\n", r.daysThisMonth)
	p("days in the year: %d\n", r.daysThisYear)
	p("this month's rewards: %.6f\n", r.monthReward)
	p("reward per pool: %.6f\n", r.dayReward)
	if r.noBWPool {
		reason := r.bwSkipReason
		if reason == "" {
			reason = "--no-bw-pool"
		}
		p("reward mode: presence only, Pool 2 repeats Pool 1 (%s)\n", reason)
	} else {
		p("reward mode: presence + bandwidth\n")
	}
	p("\n--- Presence Pool (equal shares, IP/machine dedup) ---\n")
	p("presence pool budget: %.6f\n", r.presenceBudget)
	p("Pool 1 Total: %.6f\n", r.pool1Sum)
	p("qualifying visors: %d\n", len(r.eligible))
	p("total presence shares: %.6f\n", r.totalPresenceShares)
	if r.totalPresenceShares > 0 {
		p("Skycoin Per Share (Pool 1): %.6f\n", r.presenceBudget/r.totalPresenceShares)
	}
	if r.noBWPool {
		p("\n--- Bandwidth Pool: DISABLED (budget folded into presence) ---\n")
	} else {
		p("\n--- Bandwidth Pool (sender-pays, per-IP weighted bytes^%.2f) ---\n", r.bwSatExp)
		p("bandwidth pool budget: %.6f\n", r.dayReward)
		p("Pool 2 Total: %.6f\n", r.pool2Sum)
		p("minimum bandwidth threshold: %d bytes\n", r.minBW)
		p("qualifying visors: %d\n", r.bwPoolCount)
		var totalBW uint64
		for _, ni := range r.eligible {
			if ni.Bandwidth >= r.minBW {
				totalBW += ni.Bandwidth
			}
		}
		p("total network bandwidth: %s\n", formatBytes(totalBW))
		p("contributing IPs: %d\n", len(r.ipBytes))
		p("bandwidth saturation exponent: %.2f\n", r.bwSatExp)
		if r.totalBWShares > 0 {
			// SKY per unit of pool 2 weight (bytes × ip.total^(exp-1)), so any
			// visor's reward can be reproduced as Weight × rate.
			p("Skycoin Per Pool 2 Weight Unit: %.12f\n", r.dayReward/r.totalBWShares)
			if r.bwSatExp == 1.0 {
				p("Skycoin Per GB (Pool 2): %.6f\n", r.dayReward/r.totalBWShares*1024*1024*1024)
			}
		}
	}
	p("\nUnique machines: %d\n", len(r.machineCounts))
	p("Unique IP Addresses: %d\n", len(r.ipCounts))
	p("Unique UUIDs: %d\n", len(r.uuidCounts))
	printSaturationStats(w, r.satExp, r.eligible, r.presenceBudget, r.totalPresenceShares)
	return nil
}

// writeShares is the per-visor CSV the bare command prints unless -1.
func writeShares(w io.Writer, r *rewardResult) error {
	if _, err := fmt.Fprintln(w, "Skycoin Address, Skywire Public Key, Presence Share, Bandwidth (bytes), Total Reward SKY, IP, Architecture, UUID, Interfaces, Country, XPub"); err != nil {
		return err
	}
	for _, ni := range r.eligible {
		resolved := resolveRewardAddress(ni.SkyAddr, r.date)
		xpub := ""
		if strings.HasPrefix(ni.SkyAddr, "xpub") {
			xpub = ni.SkyAddr
		}
		if _, err := fmt.Fprintf(w, "%s, %s, %.6f, %d, %.6f, %s, %s, %s, %s, %s, %s \n", resolved, ni.PK, ni.Share, ni.Bandwidth, ni.Reward, ni.IPAddr, ni.Arch, ni.UUID, ni.Interfaces, ni.Country, xpub); err != nil {
			return err
		}
	}
	return nil
}

// writeTotal is the total line that follows the statistics unless -0.
func writeTotal(w io.Writer, r *rewardResult) error {
	total := 0.0
	for _, a := range sumRewardsByAddress(r.eligible) {
		total += a.Reward
	}
	_, err := fmt.Fprintf(w, "\nTotal Reward Amount (both pools): %.6f\n", total)
	return err
}

// writeRewardTxn is the per-address payout CSV the bare command prints unless -2.
func writeRewardTxn(w io.Writer, r *rewardResult) error {
	if _, err := fmt.Fprintln(w, "Skycoin Address, Reward Amount"); err != nil {
		return err
	}
	for _, a := range sumRewardsByAddress(r.eligible) {
		if _, err := fmt.Fprintf(w, "%s, %.6f\n", resolveRewardAddress(a.SkyAddr, r.date), a.Reward); err != nil {
			return err
		}
	}
	return nil
}

// resolveRewardAddress resolves an xpub key to an external chain address that has
// never been used, recorded per reward date so every file for date gets the same
// one and no address is paid twice. Regular addresses are returned as-is.
// The xpub key should NEVER appear in public output — it is treated as private.
func resolveRewardAddress(addr, date string) string {
	if !strings.HasPrefix(addr, "xpub") {
		return addr
	}
	if xpubIndex == nil {
		x, err := deprewards.LoadXpubIndex(xpubIndexPath)
		if err != nil {
			log.Fatal("Failed to read the xpub index record: ", err)
		}
		xpubIndex = x
	}
	index, err := xpubIndex.Assign(addr, date, deprewards.NodeAddressUsed(skycoinNodeURL))
	if err != nil {
		// Paying without the chain check could reuse an address, so stop instead.
		log.Fatalf("Cannot pick an unused address for xpub %s... on %s: %v (set SKYCOINNODE or --skycoin-node to a reachable skycoin node)", addr[:20], date, err)
	}
	resolved, err := rewardconfig.DeriveExternalAddressFromXpub(addr, index)
	if err != nil {
		log.Warnf("Failed to derive address from xpub %s... at index %d: %v", addr[:20], index, err)
		// NEVER fall back to the raw xpub — it must stay private
		return "INVALID_XPUB_DERIVATION"
	}
	log.Infof("Resolved xpub %s... → %s (index %d, date %s)", addr[:20], resolved, index, date)
	return resolved
}

func mustExist(path string) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		log.Fatal("the path to the file does not exist: ", path, "\n", err)
	}
	if err != nil {
		log.Fatal("error on os.Stat(", path, "):\n", err)
	}
}

func init() {
	RootCmd.AddCommand(
		testCmd,
	)
	testCmd.Flags().SortFlags = false
	testCmd.Flags().StringVarP(&logLvl, "loglvl", "s", "info", "[ debug | warn | error | fatal | panic | trace ]")
	testCmd.Flags().StringVarP(&svcPK, "pk", "k", "", "verify services in survey for pubkey")
	testCmd.Flags().StringVarP(&svcSurveyPath, "lpath", "p", "log_collecting", "path to the surveys")
}

var testCmd = &cobra.Command{
	Use:   "svc",
	Short: "verify a visor's service config against the deployment",
	Long: `Verify that the service configuration reported in a collected survey
(node-info.json under --lpath/<pk>/) matches the prod deployment's
services-config.json — i.e. the visor is pointed at the correct
dmsg-discovery / transport-discovery / route-finder / etc.

Requires a survey for the given --pk to already be present under --lpath
(collect with 'skywire cli log'). stun_servers are omitted from the
comparison. Detects both http and dmsghttp service configs.`,
	Run: func(_ *cobra.Command, _ []string) {
		var err error
		if log == nil {
			log = logging.MustGetLogger("rewards")
		}
		if logLvl != "" {
			if lvl, err := logging.LevelFromString(logLvl); err == nil {
				logging.SetLevel(lvl)
			}
		}

		var pk1 cipher.PubKey
		err = pk1.Set(svcPK)
		if err != nil {
			log.Fatal("invalid public key\n", err)
		}

		mustExist(svcSurveyPath)
		mustExist(fmt.Sprintf("%s/%s/node-info.json", svcSurveyPath, svcPK))

		//stun_servers does not currently match between conf.skywire.skycoin.com & https://github.com/skycoin/skywire/blob/develop/services-config.json ; omit checking them until next version
		nodeInfoSvc, err = script.File(fmt.Sprintf("%s/%s/node-info.json", svcSurveyPath, svcPK)).JQ(`.services | del(.stun_servers)`).Bytes()
		if err != nil {
			log.Fatal("error parsing json with jq:\n", err)
		}

		sConf, err := script.Echo(string(deployment.ServicesJSON)).JQ(`.prod  | del(.stun_servers)`).Bytes()
		if err != nil {
			log.Fatal("error parsing json with jq:\n", err)
		}
		dConf, err := script.Echo(string(deployment.ServicesJSON)).JQ(`.prod`).Bytes()
		if err != nil {
			log.Fatal("error parsing json with jq:\n", err)
		}

		confType, err := script.File(fmt.Sprintf("%s/%s/node-info.json", svcSurveyPath, svcPK)).JQ(`.services.dmsg_discovery`).Replace("\"", "").String()
		if err != nil {
			log.Fatal("could not determine config type ; error parsing json with jq:\n", err)
		}

		if strings.HasPrefix(confType, "http://") {
			if !compareAndPrintDiffs(nodeInfoSvc, sConf, false) {
				log.Fatal("services are not configured correctly for http")
			}
			log.Info("services are configured correctly for http")
			cmdutil.Printf("%s\n", pretty.Color(pretty.Pretty(nodeInfoSvc), nil))
			return
		}

		if strings.HasPrefix(confType, "dmsg://") {
			if !compareAndPrintDiffs(nodeInfoSvc, dConf, false) {
				log.Fatal("services are not configured correctly for dmsghttp")
			}
			log.Info("services are configured correctly for dmsghttp")
			cmdutil.Printf("%s\n", pretty.Color(pretty.Pretty(nodeInfoSvc), nil))
			return
		}

		if !strings.HasPrefix(confType, "http://") && !strings.HasPrefix(confType, "dmsg://") {
			cmdutil.Printf("%s\n", pretty.Color(pretty.Pretty(nodeInfoSvc), nil))
			log.Fatal("could not determine config type from dmsg_discovery value ; invalid service configuration")
		}
	},
}

func compareAndPrintDiffs(nodeInfoData, configData []byte, noLogging bool) bool {
	var nodeInfoServices map[string]any
	var configServices map[string]any

	if err := json.Unmarshal(nodeInfoData, &nodeInfoServices); err != nil {
		if !noLogging {
			log.Fatal("error unmarshalling nodeInfoData: ", err)
		}
		return false
	}
	if err := json.Unmarshal(configData, &configServices); err != nil {
		if !noLogging {
			log.Fatal("error unmarshalling configData: ", err)
		}
		return false
	}

	return compareMaps(nodeInfoServices, configServices, noLogging)
}

func compareMaps(nodeInfoServices, configServices map[string]any, noLogging bool) bool {
	for key, value1 := range nodeInfoServices {
		if value2, ok := configServices[key]; ok {
			// Skip nil values (JSON null) — reflect.TypeOf(nil) panics
			if value1 == nil || value2 == nil {
				if value1 != value2 {
					if !noLogging {
						printDifference(key, value1, value2)
					}
					return false
				}
				continue
			}
			if reflect.TypeOf(value1).Kind() == reflect.Slice && reflect.TypeOf(value2).Kind() == reflect.Slice {
				slice1 := value1.([]any)
				slice2 := value2.([]any)
				if !sliceContains(slice1, slice2) {
					if !noLogging {
						printDifference(key, value1, value2)
					}
					return false
				}
			} else if !reflect.DeepEqual(value1, value2) {
				if !noLogging {
					printDifference(key, value1, value2)
				}
				return false
			}
		}
	}
	return true
}

func sliceContains(slice1, slice2 []any) bool {
	for _, v2 := range slice2 {
		found := false
		for _, v1 := range slice1 {
			if reflect.DeepEqual(v1, v2) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func toJSON(value any) string {
	jsonData, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(jsonData)
}

func printDifference(key string, value1, value2 any) {
	red := color.New(color.FgRed).SprintFunc()
	cmdutil.Eprintf("%s: %s != %s\n", key, red(toJSON(value1)), red(toJSON(value2))) //nolint:errcheck,gosec
}

// defaultSkycoinNode is SKYCOINNODE, the variable the reward server also broadcasts with.
func defaultSkycoinNode() string {
	if n := strings.TrimSpace(cmdutil.Getenv("SKYCOINNODE")); n != "" {
		return n
	}
	return "http://127.0.0.1:6420"
}

// unknownCountry is the country for a visor IP the GeoIP database has no country for.
// Those seen so far were all Indonesian IPs newer than the database, and a bucket of
// their own gave them a much larger regional share than the rest of Indonesia.
const unknownCountry = "ID"

// releasesFile keeps the last skywire release list read from GitHub, so the
// version minimum holds when GitHub cannot be reached.
const releasesFile = "releases.json"

// releasesFetch reads the skywire releases; tests replace it.
var releasesFetch = deprewards.ReleasesFetch

// rewardMinVersion is the minimum skywire version for reward day day: the
// release that had been out MinVersionDelay when the day ended. "" when the
// release list is neither on GitHub nor kept in dir.
func rewardMinVersion(dir string, day time.Time) string {
	path := filepath.Join(dir, releasesFile)
	var releases []deprewards.Release
	if fi, err := os.Stat(path); err != nil || time.Since(fi.ModTime()) > time.Hour {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		fetched, err := releasesFetch(ctx)
		cancel()
		if err == nil && len(fetched) > 0 {
			releases = fetched
			if err := writeAtomic(path, 0600, func(w io.Writer) error { return json.NewEncoder(w).Encode(fetched) }); err != nil {
				log.WithError(err).Warn("Could not keep the release list")
			}
		} else {
			log.WithError(err).Warn("Could not read the skywire releases from GitHub; using the kept list")
		}
	}
	if releases == nil {
		data, err := os.ReadFile(path) //nolint:gosec // a path of the reward work dir
		if err != nil || json.Unmarshal(data, &releases) != nil {
			return ""
		}
	}
	return deprewards.MinVersion(releases, day.Add(24*time.Hour))
}
