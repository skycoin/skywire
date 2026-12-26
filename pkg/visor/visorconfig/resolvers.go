// Package visorconfig pkg/visor/visorconfig/resolvers.go c3-vis-core
// ResolverConfig adds resolvers beyond dmsg_web and skynet_web, without reshaping them.
// Fields that do not apply to a kind are rejected, not ignored.
package visorconfig

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/proxyroute"
)

// Resolver kinds. A ResolverConfig with an empty Kind is a dmsg resolver —
// the far more common case, and the one that can carry its own identity.
const (
	// ResolverKindDmsg resolves <pk><suffix> hostnames over dmsg, the same
	// way the dmsg_web block does. Default when Kind is empty.
	ResolverKindDmsg = "dmsg"
	// ResolverKindSkynet resolves them over skywire routing (the router),
	// the same way the skynet_web block does.
	ResolverKindSkynet = "skynet"
)

// The default SOCKS5 ports of the two primary resolvers, kept here so conflict checks know
// what an unset port resolves to.
const (
	DefaultDmsgWebProxyPort   = 4445
	DefaultSkynetWebProxyPort = 4446
)

// ResolverConfig is one extra resolving proxy with its own listener, suffix and, for dmsg,
// identity, so a LAN can be served under a separately revocable key.
type ResolverConfig struct {
	// Name identifies the resolver in logs and as app row "resolver-<name>". It must be unique,
	// [a-z0-9-], and empty gets "r<index>".
	Name string `json:"name,omitempty"`
	// Kind is "dmsg" (default) or "skynet" — which transport the resolver
	// dials destinations over. See the ResolverKind* constants.
	Kind string `json:"kind,omitempty"`
	// Enable binds the listener at boot. A disabled entry can still be started through the
	// launcher and is not port-checked.
	Enable bool `json:"enable"`
	// SecretKey runs a dmsg resolver under its own identity (see DmsgWebConfig.SecretKey). It
	// is rejected on a skynet resolver, which always speaks as the visor.
	SecretKey *cipher.SecKey `json:"secret_key,omitempty"`
	// ProxyPort is the SOCKS5 listener port, REQUIRED, since a default would collide with
	// dmsg_web on 4445.
	ProxyPort uint `json:"proxy_port"`
	// ProxyAddr is the bind host, empty meaning loopback. Use non-loopback only on trusted
	// networks, preferably with its own SecretKey.
	ProxyAddr string `json:"proxy_addr,omitempty"`
	// DomainSuffix is the mesh TLD, empty for the kind's default (".dmsg", ".skynet"). It may
	// equal the primary's, as for a LAN gateway.
	DomainSuffix string `json:"domain_suffix,omitempty"`
	// UpstreamSOCKS takes CONNECTs not matching DomainSuffix. A set value wins, and empty
	// depends on Chain.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// UpstreamRules send chosen domains to another upstream or "direct", ahead of
	// UpstreamSOCKS. The longest suffix wins.
	UpstreamRules []proxyroute.Rule `json:"upstream_rules,omitempty"`
	// Chain (default true) chains an empty UpstreamSOCKS like the primary. Set false on a LAN
	// .dmsg gateway that must not be an open clearnet proxy.
	Chain *bool `json:"chain,omitempty"`
	// Alias is the friendly hostname label for THIS visor's own PK under this
	// resolver's suffix. Defaults to "skywire".
	Alias string `json:"alias,omitempty"`
	// SelfLoopback / SelfLoopbackAuthenticated mirror the identically-named
	// DmsgWebConfig fields; nil means on.
	SelfLoopback              *bool `json:"self_loopback,omitempty"`
	SelfLoopbackAuthenticated *bool `json:"self_loopback_authenticated,omitempty"`
	// RouteTimeout is the keepalive for routes a SKYNET resolver creates.
	// Zero uses the router default. Meaningless for a dmsg resolver.
	RouteTimeout Duration `json:"route_timeout,omitempty"`
	// The TLS interception knobs, as in DmsgWebConfig. Off by default, and an unloadable CA
	// downgrades to plain HTTP with a warning.
	TLSMITM         bool   `json:"tls_mitm,omitempty"`
	TLSPort         uint16 `json:"tls_port,omitempty"`
	TLSUpstreamPort uint16 `json:"tls_upstream_port,omitempty"`
	TLSCAPath       string `json:"tls_ca_path,omitempty"`
	TLSCAKeyPath    string `json:"tls_ca_key_path,omitempty"`
}

// Skynet reports whether this entry resolves over skywire routing.
func (r *ResolverConfig) Skynet() bool { return r.Kind == ResolverKindSkynet }

// Chained reports whether an unset UpstreamSOCKS inherits the primary's auto-chain. Nil
// means yes.
func (r *ResolverConfig) Chained() bool { return r.Chain == nil || *r.Chain }

// AppName is the launcher app row, prefixed so a resolver can never replace a built-in app
// such as "vpn-client".
func (r *ResolverConfig) AppName() string { return "resolver-" + r.Name }

// ToDmsgWeb converts this entry to a fresh DmsgWebConfig the runtime owns. Runtime changes
// to it are not written back to V1.Resolvers.
func (r *ResolverConfig) ToDmsgWeb() *DmsgWebConfig {
	return &DmsgWebConfig{
		Enable:                    r.Enable,
		SecretKey:                 r.SecretKey,
		ProxyPort:                 r.ProxyPort,
		ProxyAddr:                 r.ProxyAddr,
		DomainSuffix:              r.DomainSuffix,
		UpstreamSOCKS:             r.UpstreamSOCKS,
		UpstreamRules:             r.UpstreamRules,
		Alias:                     r.Alias,
		SelfLoopback:              r.SelfLoopback,
		SelfLoopbackAuthenticated: r.SelfLoopbackAuthenticated,
		TLSMITM:                   r.TLSMITM,
		TLSPort:                   r.TLSPort,
		TLSUpstreamPort:           r.TLSUpstreamPort,
		TLSCAPath:                 r.TLSCAPath,
		TLSCAKeyPath:              r.TLSCAKeyPath,
	}
}

// ToSkynetWeb is ToDmsgWeb's counterpart for a skynet entry. SecretKey is
// dropped on purpose — see the field comment.
func (r *ResolverConfig) ToSkynetWeb() *SkynetWebConfig {
	return &SkynetWebConfig{
		Enable:                    r.Enable,
		ProxyPort:                 r.ProxyPort,
		ProxyAddr:                 r.ProxyAddr,
		DomainSuffix:              r.DomainSuffix,
		UpstreamSOCKS:             r.UpstreamSOCKS,
		UpstreamRules:             r.UpstreamRules,
		RouteTimeout:              r.RouteTimeout,
		Alias:                     r.Alias,
		SelfLoopback:              r.SelfLoopback,
		SelfLoopbackAuthenticated: r.SelfLoopbackAuthenticated,
		TLSMITM:                   r.TLSMITM,
		TLSPort:                   r.TLSPort,
		TLSUpstreamPort:           r.TLSUpstreamPort,
		TLSCAPath:                 r.TLSCAPath,
		TLSCAKeyPath:              r.TLSCAKeyPath,
	}
}

// ResolverListenAddr renders the SOCKS5 listen address. Empty addr means loopback, and port
// 0 means disabled, rendered empty, never ":0".
func ResolverListenAddr(addr string, port uint) string {
	if port == 0 {
		return ""
	}
	if strings.TrimSpace(addr) == "" {
		addr = "127.0.0.1"
	}
	return fmt.Sprintf("%s:%d", addr, port)
}

// NormalizeResolvers fills defaults such as the name. ValidateResolvers calls it, so the
// config generator and visor see the same names.
func NormalizeResolvers(rs []ResolverConfig) {
	for i := range rs {
		if strings.TrimSpace(rs[i].Name) == "" {
			rs[i].Name = "r" + strconv.Itoa(i)
		}
	}
}

// ValidateResolvers returns the first conflict among resolvers and primaries, since a port
// clash fails silently. Only enabled ones are port-checked, and wildcards clash.
func (v *V1) ValidateResolvers() error {
	NormalizeResolvers(v.Resolvers)

	// owner tracks who claimed a given "<addr>:<port>", for the error message.
	type claim struct {
		owner string
		addr  string
	}
	byPort := map[uint][]claim{}
	claimPort := func(owner, addr string, port uint) error {
		for _, c := range byPort[port] {
			if isWildcardBindAddr(addr) || isWildcardBindAddr(c.addr) || c.addr == addr {
				return fmt.Errorf("resolver port conflict on %d: %s binds %s and %s binds %s",
					port, c.owner, ResolverListenAddr(c.addr, port), owner, ResolverListenAddr(addr, port))
			}
		}
		byPort[port] = append(byPort[port], claim{owner: owner, addr: addr})
		return nil
	}

	if v.DmsgWeb != nil && v.DmsgWeb.Enable {
		port := v.DmsgWeb.ProxyPort
		if port == 0 {
			port = DefaultDmsgWebProxyPort
		}
		if err := claimPort("dmsg_web", v.DmsgWeb.ProxyAddr, port); err != nil {
			return err
		}
	}
	if v.SkynetWeb != nil && v.SkynetWeb.Enable {
		port := v.SkynetWeb.ProxyPort
		if port == 0 {
			port = DefaultSkynetWebProxyPort
		}
		if err := claimPort("skynet_web", v.SkynetWeb.ProxyAddr, port); err != nil {
			return err
		}
	}

	seenNames := map[string]int{}
	for i := range v.Resolvers {
		r := &v.Resolvers[i]
		label := fmt.Sprintf("resolvers[%d] (%q)", i, r.Name)
		if err := validResolverName(r.Name); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		if prev, dup := seenNames[r.Name]; dup {
			return fmt.Errorf("%s: duplicate resolver name, already used by resolvers[%d]", label, prev)
		}
		seenNames[r.Name] = i

		switch r.Kind {
		case "", ResolverKindDmsg:
		case ResolverKindSkynet:
			if r.SecretKey != nil {
				return fmt.Errorf("%s: secret_key is only meaningful for a dmsg resolver; a skynet resolver "+
					"dials through this visor's router and always speaks as the visor", label)
			}
		default:
			return fmt.Errorf("%s: unknown kind %q (want %q or %q)", label, r.Kind, ResolverKindDmsg, ResolverKindSkynet)
		}
		if !r.Skynet() && r.RouteTimeout != 0 {
			return fmt.Errorf("%s: route_timeout only applies to a skynet resolver", label)
		}
		if r.ProxyPort == 0 {
			return fmt.Errorf("%s: proxy_port is required (there is no default for an additional resolver; "+
				"defaulting one would land it on top of dmsg_web's %d)", label, DefaultDmsgWebProxyPort)
		}
		if !r.Enable {
			continue
		}
		if err := claimPort("resolvers["+strconv.Itoa(i)+"] "+r.Name, r.ProxyAddr, r.ProxyPort); err != nil {
			return err
		}
	}
	return nil
}

// isWildcardBindAddr reports whether addr binds every interface, so that a
// listener on it excludes every other bind on the same port.
func isWildcardBindAddr(addr string) bool {
	switch strings.TrimSpace(addr) {
	case "0.0.0.0", "::", "[::]", "*":
		return true
	}
	return false
}

// validResolverName keeps a resolver name usable as a launcher app row and as
// a log field: lowercase letters, digits and dashes, no leading/trailing dash.
func validResolverName(name string) error {
	if name == "" {
		return fmt.Errorf("empty resolver name")
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return fmt.Errorf("resolver name %q may not start or end with '-'", name)
	}
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
		default:
			return fmt.Errorf("resolver name %q may only contain lowercase letters, digits and '-'", name)
		}
	}
	return nil
}

// ParseResolverSpec parses "<kind>:<port>[;key=value]...". Unknown keys are errors, so a
// typo cannot silently leave a resolver on loopback.
func ParseResolverSpec(spec string) (ResolverConfig, error) {
	var out ResolverConfig
	parts := strings.Split(strings.TrimSpace(spec), ";")
	head := strings.TrimSpace(parts[0])
	colon := strings.LastIndex(head, ":")
	if colon < 0 {
		return out, fmt.Errorf("resolver spec %q: want <kind>:<port>[;key=value…]", spec)
	}
	out.Kind = strings.ToLower(strings.TrimSpace(head[:colon]))
	switch out.Kind {
	case "", ResolverKindDmsg:
		out.Kind = ResolverKindDmsg
	case ResolverKindSkynet:
	default:
		return out, fmt.Errorf("resolver spec %q: unknown kind %q (want %q or %q)",
			spec, out.Kind, ResolverKindDmsg, ResolverKindSkynet)
	}
	port, err := strconv.ParseUint(strings.TrimSpace(head[colon+1:]), 10, 16)
	if err != nil || port == 0 {
		return out, fmt.Errorf("resolver spec %q: invalid port %q", spec, head[colon+1:])
	}
	out.ProxyPort = uint(port)
	out.Enable = true // an entry in RESOLVERS is a request to run it

	for _, kv := range parts[1:] {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		eq := strings.Index(kv, "=")
		if eq < 0 {
			return out, fmt.Errorf("resolver spec %q: option %q is not key=value", spec, kv)
		}
		key := strings.ToLower(strings.TrimSpace(kv[:eq]))
		val := strings.TrimSpace(kv[eq+1:])
		switch key {
		case "name":
			out.Name = val
		case "addr":
			out.ProxyAddr = val
		case "suffix":
			// Tolerate "dmsg" for ".dmsg": the leading dot is easy to drop in a
			// shell array and a suffix without it matches nothing.
			if val != "" && !strings.HasPrefix(val, ".") {
				val = "." + val
			}
			out.DomainSuffix = val
		case "sk":
			if out.Kind == ResolverKindSkynet {
				return out, fmt.Errorf("resolver spec %q: sk= is only meaningful for a dmsg resolver", spec)
			}
			var sk cipher.SecKey
			if err := sk.Set(val); err != nil {
				return out, fmt.Errorf("resolver spec %q: invalid sk=: %w", spec, err)
			}
			out.SecretKey = &sk
		case "upstream":
			out.UpstreamSOCKS = val
		case "chain":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return out, fmt.Errorf("resolver spec %q: chain= wants true/false, got %q", spec, val)
			}
			out.Chain = &b
		case "alias":
			out.Alias = val
		case "enable":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return out, fmt.Errorf("resolver spec %q: enable= wants true/false, got %q", spec, val)
			}
			out.Enable = b
		default:
			return out, fmt.Errorf("resolver spec %q: unknown option %q (want name, addr, suffix, sk, upstream, chain, alias or enable)", spec, key)
		}
	}
	return out, nil
}

// FormatResolverSpec writes r in the grammar ParseResolverSpec reads, so a
// live change can be saved back to RESOLVERS. JSON-only fields are not kept.
func FormatResolverSpec(r ResolverConfig) string {
	kind := r.Kind
	if kind == "" {
		kind = ResolverKindDmsg
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s:%d", kind, r.ProxyPort)
	opt := func(key, val string) {
		if val != "" {
			fmt.Fprintf(&b, ";%s=%s", key, val)
		}
	}
	opt("name", r.Name)
	opt("addr", r.ProxyAddr)
	opt("suffix", r.DomainSuffix)
	if r.SecretKey != nil {
		opt("sk", r.SecretKey.Hex())
	}
	opt("upstream", r.UpstreamSOCKS)
	if r.Chain != nil {
		opt("chain", strconv.FormatBool(*r.Chain))
	}
	opt("alias", r.Alias)
	if !r.Enable {
		opt("enable", "false")
	}
	return b.String()
}

// FormatResolverSpecs is the comma-separated form of rs, for RESOLVERS.
func FormatResolverSpecs(rs []ResolverConfig) string {
	specs := make([]string, len(rs))
	for i, r := range rs {
		specs[i] = FormatResolverSpec(r)
	}
	return strings.Join(specs, ",")
}

// ParseResolverSpecs parses a comma-separated list of specs, as cmdutil.SkyenvArray gives
// them, naming unnamed entries.
func ParseResolverSpecs(csv string) ([]ResolverConfig, error) {
	var out []ResolverConfig
	for spec := range strings.SplitSeq(csv, ",") {
		if strings.TrimSpace(spec) == "" {
			continue
		}
		r, err := ParseResolverSpec(spec)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	// Sort before naming, so a regen gives a byte-identical config and r0/r1 names do not
	// shuffle.
	slices.SortStableFunc(out, func(a, b ResolverConfig) int {
		return cmp.Compare(a.ProxyPort, b.ProxyPort)
	})
	NormalizeResolvers(out)
	return out, nil
}
