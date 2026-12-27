package clireward

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

type rewardTestVisor struct {
	addr    string
	err     error
	deleted bool
}

func (v *rewardTestVisor) GetRewardAddress() (string, error) { return v.addr, nil }
func (v *rewardTestVisor) DeleteRewardAddress() error        { v.deleted = true; return v.err }

func TestRewardAddressDelete(t *testing.T) {
	file := filepath.Join(t.TempDir(), "reward.txt")

	visor := &rewardTestVisor{addr: "a"}
	set, err := rewardAddressDelete(visor, file)
	require.NoError(t, err)
	require.True(t, set && visor.deleted, "the visor was not asked")

	set, err = rewardAddressDelete(&rewardTestVisor{}, file)
	require.NoError(t, err)
	require.False(t, set)

	_, err = rewardAddressDelete(&rewardTestVisor{addr: "a", err: errors.New("no")}, file)
	require.Error(t, err)

	set, err = rewardAddressDelete(nil, file)
	require.NoError(t, err)
	require.False(t, set)

	require.NoError(t, os.WriteFile(file, []byte("a"), 0o600))
	set, err = rewardAddressDelete(nil, file)
	require.NoError(t, err)
	require.True(t, set)
	require.NoFileExists(t, file)

	// A folder that is not empty stands for any other error, such as no permission.
	_, err = rewardAddressDelete(nil, t.TempDir()+"/..")
	require.Error(t, err)
}
