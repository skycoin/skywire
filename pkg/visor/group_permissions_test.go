//go:build !js

package visor

import (
	"testing"

	"github.com/stretchr/testify/require"

	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestGroupPermissionsInfoAndValidation(t *testing.T) {
	v, _, ids := newGroupHistoryPurgeVisor(t, skychatgroup.StatusActive)
	r, _, err := v.grouping.store.Get(ids[0])
	require.NoError(t, err)
	v.conf = &visorconfig.V1{Common: &visorconfig.Common{PK: r.OwnerPK}}
	info, err := v.GroupGet(ids[0])
	require.NoError(t, err)
	require.True(t, info.Permissions["send_messages"])
	require.False(t, info.Permissions["pin_messages"])
	require.True(t, info.CanPin, "the founder may pin")
	require.True(t, info.CanInvite)
	require.True(t, info.CanChangeInfo)
	require.Zero(t, info.SlowModeSec)

	_, err = v.GroupSetPermissions(visorapi.GroupPermissionsArgs{ID: ids[0], Set: map[string]bool{"stickers": false}})
	require.ErrorContains(t, err, "unknown permission")
	_, err = v.GroupSetPermissions(visorapi.GroupPermissionsArgs{ID: ids[0], SlowMode: "7s"})
	require.ErrorContains(t, err, "slow mode")
	_, err = v.GroupPin(visorapi.GroupPinArgs{ID: ids[0], TS: 1, Pin: true})
	require.ErrorContains(t, err, "no message")
}
