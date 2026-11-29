package pin

import (
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStorePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pin.json")
	s, err := OpenStore(path)
	require.NoError(t, err)
	require.Empty(t, s.List())
	require.NoError(t, s.SetPinned("g1", true))
	require.NoError(t, s.SetPinned("02aa", true))
	require.NoError(t, s.SetPinned("g1", true), "pinning again keeps the place")
	require.Equal(t, []string{"02aa", "g1"}, s.List(), "the newest pin goes on top")
	require.ErrorIs(t, s.SetPinned("", true), ErrBadKey)

	s, err = OpenStore(path)
	require.NoError(t, err)
	require.Equal(t, []string{"02aa", "g1"}, s.List())
	require.True(t, s.Pinned("g1"))
	require.NoError(t, s.SetPinned("g1", false))
	require.NoError(t, s.SetPinned("g1", false))
	require.Equal(t, []string{"02aa"}, s.List())

	var none *Store
	require.False(t, none.Pinned("x"))
	require.Empty(t, none.List())
}

func TestStoreFull(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "pin.json"))
	require.NoError(t, err)
	for i := 0; i < MaxEntries; i++ {
		require.NoError(t, s.SetPinned("k"+strconv.Itoa(i), true))
	}
	require.ErrorIs(t, s.SetPinned("one-more", true), ErrFull)
}
