// Package address pkg/skychat/address/address.go c3-app-chat
//
// The skychat:// address grammar: skychat://<pk> is a person, /<group-id> a group or
// channel. It is short for QR codes, but the host must be asked what the group is.
package address

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Scheme is the URI prefix, whose slashes mark the pk as a host.
// Older invite links start with skychat:invite: instead.
const Scheme = "skychat://"

// inviteScheme is the invite link prefix, copied from pkg/skychat/group so this package has
// no dependency on the group model. It can never change.
const inviteScheme = "skychat:invite:"

// pkHexLen is the length of a hex-encoded 33-byte compressed secp256k1
// public key.
const pkHexLen = 66

var (
	// ErrEmpty is returned for input that is blank once trimmed.
	ErrEmpty = errors.New("skychat address: empty")

	// ErrIsInvite marks input that is a group invite link, so one paste box can route it to the
	// invite parser.
	ErrIsInvite = errors.New("skychat address: this is an invite link, not an address")
)

// Kind is what an address points at.
type Kind string

const (
	// KindDM — a bare public key: a person, opened as a 1:1 chat.
	KindDM Kind = "dm"

	// KindGroup is a public key and group ID. The address cannot say whether it is a channel,
	// so only the host visor can.
	KindGroup Kind = "group"
)

// Address is a parsed skychat address.
type Address struct {
	// PK is the visor the address names: the peer for a DM, the group's
	// host for a group address.
	PK cipher.PubKey

	// GroupID is the group's UUID, empty for a DM address.
	GroupID string
}

// Kind reports what this address points at.
func (a Address) Kind() Kind {
	if a.GroupID != "" {
		return KindGroup
	}
	return KindDM
}

// TargetsGroup reports whether this address names a group or channel rather
// than a person.
func (a Address) TargetsGroup() bool { return a.GroupID != "" }

// String returns the canonical lowercase hex form, since addresses are compared and
// deduplicated as strings.
func (a Address) String() string {
	s := Scheme + strings.ToLower(a.PK.Hex())
	if a.GroupID != "" {
		s += "/" + a.GroupID
	}
	return s
}

// DM returns the address of a peer's 1:1 chat.
func DM(pk cipher.PubKey) Address { return Address{PK: pk} }

// Group returns the address of a group or channel hosted by pk.
func Group(pk cipher.PubKey, groupID string) Address {
	return Address{PK: pk, GroupID: groupID}
}

// Parse reads <pk> or <pk>/<group-id>, with or without skychat://, trimming space and a
// trailing slash. Bare keys are saved by users, and invite links return ErrIsInvite.
func Parse(s string) (Address, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Address{}, ErrEmpty
	}
	if strings.HasPrefix(strings.ToLower(s), inviteScheme) {
		return Address{}, ErrIsInvite
	}
	// Only the scheme is matched case-insensitively. The group ID is compared byte for byte, so
	// leave it as given.
	if len(s) >= len(Scheme) && strings.EqualFold(s[:len(Scheme)], Scheme) {
		s = s[len(Scheme):]
	}
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return Address{}, ErrEmpty
	}

	pkPart, groupPart, _ := strings.Cut(s, "/")
	if strings.Contains(groupPart, "/") {
		return Address{}, fmt.Errorf("skychat address: unexpected extra path segment in %q", s)
	}

	// Check length first, so a truncated paste gets a clearer error than a decode failure.
	pkPart = strings.ToLower(pkPart)
	if len(pkPart) != pkHexLen {
		return Address{}, fmt.Errorf("skychat address: public key must be %d hex characters, got %d", pkHexLen, len(pkPart))
	}
	var pk cipher.PubKey
	if err := pk.Set(pkPart); err != nil {
		return Address{}, fmt.Errorf("skychat address: invalid public key: %w", err)
	}

	if groupPart == "" {
		return Address{PK: pk}, nil
	}
	// Group IDs are uuid.NewString() values, so reject typos here rather than after a 15s probe.
	if _, err := uuid.Parse(groupPart); err != nil {
		return Address{}, fmt.Errorf("skychat address: invalid group id %q", groupPart)
	}
	return Address{PK: pk, GroupID: groupPart}, nil
}

// LooksLikeInvite reports whether s looks like a group invite link, to route input before
// parsing.
func LooksLikeInvite(s string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), inviteScheme)
}
