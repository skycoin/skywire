// Package contacts pkg/contacts/resolver.go c3-vis-core
//
// Contacts as names in the resolving proxies and SkyDNS: a contact named
// "My Home Server" with one skywire key is reachable as myhomeserver.dmsg and
// myhomeserver.skynet, and each of its services as <service>.<name>.dmsg.
// The names stay on this visor; nothing here is published.
package contacts

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Service is a named port on a contact's visor, so jellyfin.<name>.dmsg
// reaches that port without the port in the URL.
type Service struct {
	Name string `json:"name"`
	Port uint16 `json:"port"`
}

// String is the service as its vCard value, "name=port".
func (s Service) String() string { return s.Name + "=" + strconv.Itoa(int(s.Port)) }

// ParseService reads "name=port", e.g. "jellyfin=8096". The name is turned
// into a DNS label with [Label].
func ParseService(s string) (Service, error) {
	name, port, ok := strings.Cut(strings.TrimSpace(s), "=")
	label := Label(name)
	p, err := strconv.ParseUint(strings.TrimSpace(port), 10, 16)
	if !ok || label == "" || err != nil || p == 0 {
		return Service{}, fmt.Errorf("service %q: want name=port, e.g. jellyfin=8096", s)
	}
	return Service{Name: label, Port: uint16(p)}, nil
}

// Label turns a contact or service name into one DNS label: lowercase, every
// run of characters outside a-z and 0-9 becomes one "-", with no "-" at
// either end, cut to 63 characters (RFC 1035 section 2.3.4). "My Home
// Server" becomes "my-home-server". A name with no letter or digit has no
// label.
func Label(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	out := b.String()
	if len(out) > 63 {
		out = strings.TrimRight(out[:63], "-")
	}
	return out
}

// reservedLabelRe matches the labels the resolver already answers: the visor
// itself, its status pages and the deployment services (pkg/visor
// resolverAliasMap, serviceAliasMap and dmsgServerAliases).
var reservedLabelRe = regexp.MustCompile(`^(skywire|home|self|status|tpd|ar|rf|sd|ut|dmsgd|rewards|rsn[0-9]*|tsn[0-9]*|dmsg[0-9]*)$`)

// ReservedLabel reports whether label is a built-in resolver name, which a
// contact can never take.
func ReservedLabel(label string) bool { return reservedLabelRe.MatchString(label) }

// NamedVisor is the visor a contact's label reaches, with its services.
type NamedVisor struct {
	Name     string            `json:"name"`
	PK       cipher.PubKey     `json:"pk"`
	Services map[string]uint16 `json:"services,omitempty"`
}

// ResolverNames maps each usable contact label to its visor. A contact gets no
// name when its label is empty or reserved, when it has several keys, or when
// another contact has the same label; each such case is in problems. A
// contact with no key is left out silently, since it is not a visor.
func ResolverNames(list []Contact) (names map[string]NamedVisor, problems []string) {
	names = make(map[string]NamedVisor)
	taken := make(map[string]string)
	for _, c := range list {
		if len(c.Keys) == 0 {
			continue
		}
		label := Label(c.Name)
		switch {
		case label == "":
			problems = append(problems, fmt.Sprintf("contact %q has no letter or digit for a name", c.Name))
			continue
		case ReservedLabel(label):
			problems = append(problems, fmt.Sprintf("contact %q: %q is a built-in name", c.Name, label))
			continue
		case len(c.Keys) > 1:
			problems = append(problems, fmt.Sprintf("contact %q has %d keys, so %q names none of them", c.Name, len(c.Keys), label))
			continue
		}
		if other, dup := taken[label]; dup {
			problems = append(problems, fmt.Sprintf("contacts %q and %q are both %q", other, c.Name, label))
			delete(names, label)
			continue
		}
		taken[label] = c.Name
		v := NamedVisor{Name: c.Name, PK: c.Keys[0]}
		for _, s := range c.Services {
			if v.Services == nil {
				v.Services = make(map[string]uint16)
			}
			v.Services[s.Name] = s.Port
		}
		names[label] = v
	}
	slices.Sort(problems)
	return names, problems
}

// LabelProblem says why a contact gets no resolver name.
type LabelProblem string

// The problems, in the order they are checked.
const (
	LabelEmpty       LabelProblem = "empty"
	LabelReserved    LabelProblem = "reserved"
	LabelSeveralKeys LabelProblem = "keys"
	LabelTaken       LabelProblem = "taken"
)

// LabelFor is the resolver name c gets beside the contacts in list, by the rules
// of [ResolverNames]. With LabelTaken, other is the contact with the same label.
func LabelFor(list []Contact, c Contact) (label string, problem LabelProblem, other string) {
	label = Label(c.Name)
	switch {
	case label == "":
		return "", LabelEmpty, ""
	case ReservedLabel(label):
		return label, LabelReserved, ""
	case len(c.Keys) > 1:
		return label, LabelSeveralKeys, ""
	}
	for _, o := range list {
		if o.UID != c.UID && len(o.Keys) == 1 && Label(o.Name) == label {
			return label, LabelTaken, o.Name
		}
	}
	return label, "", ""
}
