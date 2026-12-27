// Package profile pkg/skychat/profile/profile.go c3-app-chat
//
// A visor's self-stated display name and avatar. Nothing is verified, so treat every field
// as untrusted text. The avatar is capped because strangers can fetch it.
package profile

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	// PNG and JPEG only, registered for image.DecodeConfig, to stay conservative on a port
	// exposed to strangers.
	_ "image/jpeg"
	_ "image/png"
)

const (
	// MaxNameLen bounds a display name, matching the UI's cap on local nicknames.
	MaxNameLen = 40

	// MaxAvatarDim is the largest avatar edge in pixels, 2x the 120px profile dialog. It is
	// enforced by decoding the image.
	MaxAvatarDim = 256

	// MaxAvatarBytes bounds the encoded image so its base64 fits the message.MaxFrameSize
	// (64 KB) profile frame. An oversize frame looks to the asker like no profile.
	MaxAvatarBytes = 32 * 1024
)

// Avatar MIME types. Derived from the decoded image rather than taken from
// the sender, so a JPEG cannot arrive labeled as something else.
const (
	MimePNG  = "image/png"
	MimeJPEG = "image/jpeg"
)

var (
	// ErrAvatarTooLarge means the encoded image exceeds MaxAvatarBytes.
	ErrAvatarTooLarge = errors.New("skychat profile: avatar too large")

	// ErrAvatarDimensions means an edge exceeds MaxAvatarDim. The app maps its "avatar must
	// be" prefix to HTTP 400 across net/rpc, see isProfileInputError.
	ErrAvatarDimensions = fmt.Errorf("skychat profile: avatar must be at most %dx%d pixels", MaxAvatarDim, MaxAvatarDim)

	// ErrAvatarFormat means the bytes did not decode as PNG or JPEG.
	ErrAvatarFormat = errors.New("skychat profile: avatar must be a PNG or JPEG image")
)

// Profile is what a visor publishes about itself. All fields are optional and an empty one
// is a valid answer, not an error.
type Profile struct {
	// Name is the display name, already trimmed and length-bounded.
	Name string `json:"name,omitempty"`

	// Avatar is the raw PNG or JPEG, within MaxAvatarDim and MaxAvatarBytes. It is not a data
	// URI, so no unvalidated MIME type goes on the wire.
	Avatar []byte `json:"avatar,omitempty"`

	// AvatarMime is the image's type as DECODED, one of the Mime
	// constants. Never trusted from input.
	AvatarMime string `json:"avatar_mime,omitempty"`

	// Updated is when the profile was last written, UTC. It is self-reported, so it only orders
	// one visor's own revisions.
	Updated time.Time `json:"updated,omitzero"`
}

// IsZero reports whether this profile says nothing at all.
func (p Profile) IsZero() bool {
	return p.Name == "" && len(p.Avatar) == 0
}

// AvatarSet reports whether a usable image is present.
func (p Profile) AvatarSet() bool {
	return len(p.Avatar) > 0 && p.AvatarMime != ""
}

// AvatarDataURI returns the avatar for an <img src>, or "" if none. The MIME type is always
// the decoded one, never a claimed one.
func (p Profile) AvatarDataURI() string {
	if !p.AvatarSet() {
		return ""
	}
	return "data:" + p.AvatarMime + ";base64," + base64.StdEncoding.EncodeToString(p.Avatar)
}

// Normalize cleans and validates a profile, both local and received. A long name is
// truncated, but an undecodable avatar is rejected.
func Normalize(p Profile) (Profile, error) {
	out := Profile{
		Name:    NormalizeName(p.Name),
		Updated: p.Updated,
	}
	if len(p.Avatar) > 0 {
		mime, err := ValidateAvatar(p.Avatar)
		if err != nil {
			return Profile{}, err
		}
		out.Avatar = p.Avatar
		out.AvatarMime = mime
	}
	if out.Updated.IsZero() {
		out.Updated = time.Now().UTC()
	} else {
		out.Updated = out.Updated.UTC()
	}
	return out, nil
}

// NormalizeName trims, collapses whitespace and truncates to MaxNameLen runes, not bytes,
// so no rune is cut.
func NormalizeName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > MaxNameLen {
		r = r[:MaxNameLen]
	}
	return strings.TrimSpace(string(r))
}

// DecodeAvatar turns a data URI or bare base64 into image bytes, ignoring the declared MIME
// type. Empty input gives no bytes and no error, which clears the avatar.
func DecodeAvatar(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if strings.HasPrefix(s, "data:") {
		i := strings.Index(s, ",")
		if i < 0 {
			return nil, fmt.Errorf("%w: malformed data URI", ErrAvatarFormat)
		}
		if !strings.Contains(strings.ToLower(s[:i]), ";base64") {
			return nil, fmt.Errorf("%w: data URI must be base64", ErrAvatarFormat)
		}
		s = s[i+1:]
	}
	// Strip whitespace so hand-wrapped or pretty-printed base64 still decodes.
	s = strings.Join(strings.Fields(s), "")
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAvatarFormat, err)
	}
	return b, nil
}

// ValidateAvatar checks size, format and dimensions and returns the MIME type. The byte cap
// goes first and only the config is decoded, as strangers can reach this.
func ValidateAvatar(b []byte) (string, error) {
	if len(b) == 0 {
		return "", ErrAvatarFormat
	}
	if len(b) > MaxAvatarBytes {
		return "", fmt.Errorf("%w: %d bytes, max %d", ErrAvatarTooLarge, len(b), MaxAvatarBytes)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrAvatarFormat, err)
	}
	var mime string
	switch format {
	case "png":
		mime = MimePNG
	case "jpeg":
		mime = MimeJPEG
	default:
		return "", fmt.Errorf("%w: got %q", ErrAvatarFormat, format)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return "", fmt.Errorf("%w: got %dx%d", ErrAvatarDimensions, cfg.Width, cfg.Height)
	}
	if cfg.Width > MaxAvatarDim || cfg.Height > MaxAvatarDim {
		return "", fmt.Errorf("%w: got %dx%d", ErrAvatarDimensions, cfg.Width, cfg.Height)
	}
	return mime, nil
}
