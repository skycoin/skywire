package history

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMemStore(t *testing.T) {
	limits := DefaultLimits()
	limits.PerPeerCap = 3
	s, err := NewMemStore(limits)
	require.NoError(t, err)
	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		require.NoError(t, s.Append(Message{Peer: "p", ID: string(rune('a' + i)), Text: "m", Timestamp: t0.Add(time.Duration(i) * time.Minute)}))
	}
	got, err := s.ListByPeer("p", 0)
	require.NoError(t, err)
	require.Len(t, got, 3, "the cap evicts the oldest")
	require.Equal(t, "b", got[0].ID)

	ok, err := s.DeleteByID("p", "c")
	require.NoError(t, err)
	require.True(t, ok)
	peers, _ := s.Peers() //nolint:errcheck
	require.Equal(t, []string{"p"}, peers)

	g := GroupMessage{GroupID: "g", SenderPK: "x", Text: "hi", Timestamp: t0}
	require.NoError(t, s.AppendGroup(g))
	require.NoError(t, s.AppendGroup(g), "a repeat is not an error")
	gm, _ := s.ListByGroup("g", 0) //nolint:errcheck
	require.Len(t, gm, 1, "a repeat is stored once")
	since, _ := s.ListGroupSince("g", t0.Add(-time.Second)) //nolint:errcheck
	require.Len(t, since, 1)
	before, _ := s.ListGroupBefore("g", t0, 10) //nolint:errcheck
	require.Empty(t, before)

	res, err := s.Import([]Message{{Peer: "p", ID: "b", Text: "m", Timestamp: t0.Add(time.Minute)}, {Peer: "q", Text: "new", Timestamp: t0}}, []GroupMessage{g})
	require.NoError(t, err)
	require.Equal(t, 1, res.Messages)
	require.Equal(t, 2, res.Duplicates)

	n, err := s.DeletePeer("q")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.ErrorIs(t, s.Append(Message{Text: "x"}), ErrEmptyPeer)
}
