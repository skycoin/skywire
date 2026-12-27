// Package group pkg/skychat/group/invite.go c3-app-chat
//
// The invite payload, "skychat:invite:<base64url(json(Invite))>". It is unsigned, and the
// visor allowlist plus the AES key gate access.
package group

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
)

// inviteURIScheme prefixes every invite link, using ":" rather than "://" to stay short.
const inviteURIScheme = "skychat:invite:"

// Invite is the content of an invite link, what an invitee needs to create a Record and
// subscribe.
type Invite struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	OwnerPK cipher.PubKey `json:"owner_pk"`
	Port    uint16        `json:"port"`
	Mode    Mode          `json:"mode"`

	// Kind tells a channel from a public group, since both are ModePublic. It is untrusted,
	// checked against Mode, and derived from Mode when absent.
	Kind Kind `json:"kind,omitempty"`

	// Admins are further PKs to ask for admission when the founder (OwnerPK, tried first) does
	// not answer. Older links and joiners use the founder alone.
	Admins []cipher.PubKey `json:"admins,omitempty"`

	// PoWBits is the join proof of work, paid before dialing. It is untrusted and clamped to
	// MaxJoinPoWBits on read, and the responder checks its own requirement.
	PoWBits uint8 `json:"pow_bits,omitempty"`

	// AESKey is normally absent, even for ModePrivate, and comes in JoinResponseMsg instead.
	// Older links that carry it are still accepted.
	AESKey []byte `json:"aes_key,omitempty"`
}

// AdmissionTargets returns the PKs that may admit us, founder then named admins, without
// self. See admissionOrder for the order and cap.
func (inv Invite) AdmissionTargets(self cipher.PubKey) []cipher.PubKey {
	return admissionOrder(inv.OwnerPK, self, inv.Admins)
}

// EncodeInvite returns the printable invite-link form.
func EncodeInvite(inv Invite) (string, error) {
	if !inv.Mode.IsValid() {
		return "", fmt.Errorf("group invite: invalid mode %q", inv.Mode)
	}
	// A private invite may carry no key, but a key that is present must be 32 bytes.
	if len(inv.AESKey) > 0 && len(inv.AESKey) != 32 {
		return "", fmt.Errorf("group invite: AES key must be 32 bytes, got %d", len(inv.AESKey))
	}
	if inv.Mode == ModePublic && len(inv.AESKey) > 0 {
		return "", fmt.Errorf("group invite: public mode must not carry an AES key")
	}
	if err := checkInviteKind(inv); err != nil {
		return "", err
	}
	body, err := json.Marshal(inv)
	if err != nil {
		return "", fmt.Errorf("group invite: marshal: %w", err)
	}
	return inviteURIScheme + base64.RawURLEncoding.EncodeToString(body), nil
}

// DecodeInvite parses an invite link, tolerating surrounding whitespace from pasting.
func DecodeInvite(s string) (Invite, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, inviteURIScheme) {
		return Invite{}, fmt.Errorf("group invite: missing %q prefix", inviteURIScheme)
	}
	payload := strings.TrimPrefix(s, inviteURIScheme)
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Invite{}, fmt.Errorf("group invite: base64 decode: %w", err)
	}
	var inv Invite
	if err := json.Unmarshal(body, &inv); err != nil {
		return Invite{}, fmt.Errorf("group invite: json unmarshal: %w", err)
	}
	if !inv.Mode.IsValid() {
		return Invite{}, fmt.Errorf("group invite: invalid mode %q", inv.Mode)
	}
	if len(inv.AESKey) > 0 && len(inv.AESKey) != 32 {
		return Invite{}, fmt.Errorf("group invite: AES key must be 32 bytes, got %d", len(inv.AESKey))
	}
	if inv.Mode == ModePublic && len(inv.AESKey) > 0 {
		return Invite{}, fmt.Errorf("group invite: public mode must not carry an AES key")
	}
	if err := checkInviteKind(inv); err != nil {
		return Invite{}, err
	}
	if inv.ID == "" {
		return Invite{}, fmt.Errorf("group invite: empty ID")
	}
	if inv.OwnerPK == (cipher.PubKey{}) {
		return Invite{}, fmt.Errorf("group invite: empty OwnerPK")
	}
	if inv.Port == 0 {
		return Invite{}, fmt.Errorf("group invite: zero Port")
	}
	inv.PoWBits = clampJoinPoWBits(inv.PoWBits)
	return inv, nil
}

// checkInviteKind requires a non-empty Kind to agree with Mode, or the record could
// expect encrypted bodies on a plaintext feed.
func checkInviteKind(inv Invite) error {
	if inv.Kind == "" {
		return nil
	}
	if !inv.Kind.IsValid() {
		return fmt.Errorf("group invite: invalid kind %q", inv.Kind)
	}
	if modeForKind(inv.Kind) != inv.Mode {
		return fmt.Errorf("group invite: kind %q does not match mode %q", inv.Kind, inv.Mode)
	}
	return nil
}

// InviteKind returns the invite's kind, falling back to Mode for legacy links. Callers
// should use it.
func (inv Invite) InviteKind() Kind {
	if inv.Kind == "" {
		return kindForMode(inv.Mode)
	}
	return inv.Kind
}

// GenerateAESKey returns a fresh 32-byte key sourced from
// crypto/rand. Used at create time for ModePrivate groups.
func GenerateAESKey() ([]byte, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, fmt.Errorf("group invite: gen AES key: %w", err)
	}
	return k, nil
}
