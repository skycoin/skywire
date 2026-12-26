// Package visor pkg/visor/profile.go c3-vis-core
// The visor side of skychat profiles. Content rules are in pkg/skychat/profile, and the
// transport is the group manager's describe port.
package visor

import (
	"context"
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	skychataddr "github.com/skycoin/skywire/pkg/skychat/address"
	skychatprofile "github.com/skycoin/skywire/pkg/skychat/profile"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ErrProfileDisabled is returned when the profile store failed to open. An empty profile is
// not an error.
var ErrProfileDisabled = errors.New("profile: store not initialized")

// profileFetchBudget caps one remote profile fetch, both paths together. The
// dialogs that ask stay usable while it runs and say when it gave up.
const profileFetchBudget = 20 * time.Second

// profileStore returns the visor's own profile store, or nil.
func (v *Visor) profileStore() *skychatprofile.Store {
	v.initLock.RLock()
	defer v.initLock.RUnlock()
	return v.grouping.profile
}

// ProfileGet returns this visor's published profile. An unset one is empty with key and
// address filled in, not an error.
func (v *Visor) ProfileGet() (visorapi.Profile, error) {
	store := v.profileStore()
	if store == nil {
		return visorapi.Profile{}, ErrProfileDisabled
	}
	p, err := store.Load()
	if err != nil {
		return visorapi.Profile{}, err
	}
	return toProfile(v.conf.PK, p), nil
}

// ProfileSet writes the profile and returns what was stored, which normalization may have
// trimmed, so show that to the user.
func (v *Visor) ProfileSet(args visorapi.ProfileSetArgs) (visorapi.Profile, error) {
	store := v.profileStore()
	if store == nil {
		return visorapi.Profile{}, ErrProfileDisabled
	}
	if args.Clear {
		if err := store.Clear(); err != nil {
			return visorapi.Profile{}, err
		}
		return toProfile(v.conf.PK, skychatprofile.Profile{}), nil
	}
	avatar, err := skychatprofile.DecodeAvatar(args.Avatar)
	if err != nil {
		return visorapi.Profile{}, err
	}
	saved, err := store.Save(skychatprofile.Profile{Name: args.Name, Avatar: avatar})
	if err != nil {
		return visorapi.Profile{}, err
	}
	return toProfile(v.conf.PK, saved), nil
}

// ProfileFetch asks pk for its profile, using the local store for zero or own PK. An error
// means the peer could not be asked, and the PK is a fine fallback.
func (v *Visor) ProfileFetch(pk cipher.PubKey) (visorapi.Profile, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.Profile{}, ErrGroupingDisabled
	}
	if pk == (cipher.PubKey{}) || pk == v.conf.PK {
		return v.ProfileGet()
	}
	ctx, cancel := context.WithTimeout(context.Background(), profileFetchBudget)
	defer cancel()
	p, err := mgr.FetchProfile(ctx, pk)
	if err != nil {
		return visorapi.Profile{}, err
	}
	return toProfile(pk, p), nil
}

// toProfile converts a stored/fetched profile into the RPC shape, deriving
// the data URI and the address from the key the caller asked about.
func toProfile(pk cipher.PubKey, p skychatprofile.Profile) visorapi.Profile {
	return visorapi.Profile{
		PK:      pk,
		Name:    p.Name,
		Avatar:  p.AvatarDataURI(),
		Updated: p.Updated,
		Address: skychataddr.DM(pk).String(),
	}
}
