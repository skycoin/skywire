// Package registry pkg/cxo/skyobject/registry/array_refs_test.go c2-net-cxo
package registry

import (
	"testing"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"
)

type linkTarget struct{ Name string }

type linkHolder struct {
	Slice []linkOne
	Array [2]linkOne
}

type linkOne struct {
	To Ref `skyobject:"schema=test.linkTarget"`
}

type splitterRecording struct {
	*dummyPack
	seen map[cipher.SHA256]bool
	err  error
}

func (s *splitterRecording) Pre(key cipher.SHA256) (int, error) {
	s.seen[key] = true
	return 0, nil
}

func (s *splitterRecording) Get(key cipher.SHA256) ([]byte, int, error) {
	s.seen[key] = true
	val, err := s.dummyPack.Get(key)
	return val, 0, err
}

func (s *splitterRecording) Fail(err error) { s.err = err }

func (s *splitterRecording) Go(fn func()) { fn() }

// References inside slices and arrays are followed.
func TestReferencesInArraysAreFollowed(t *testing.T) {
	reg := NewRegistry(func(r *Reg) {
		r.Register("test.linkTarget", linkTarget{})
		r.Register("test.linkOne", linkOne{})
		r.Register("test.linkHolder", linkHolder{})
	})
	pack := testPackReg(reg)
	links := make([]linkOne, 3)
	for i := range links {
		require.NoError(t, links[i].To.SetValue(pack, &linkTarget{Name: string(rune('a' + i))}))
	}
	sch, err := reg.SchemaByName("test.linkHolder")
	require.NoError(t, err)
	d := Dynamic{Schema: sch.Reference()}
	require.NoError(t, d.SetValue(pack, &linkHolder{Slice: links[:1], Array: [2]linkOne{links[1], links[2]}}))

	walked := map[cipher.SHA256]bool{}
	require.NoError(t, d.Walk(pack, func(hash cipher.SHA256, _ int) (bool, error) {
		walked[hash] = true
		return true, nil
	}))
	s := &splitterRecording{dummyPack: pack, seen: map[cipher.SHA256]bool{}}
	d.Split(s)
	require.NoError(t, s.err)
	for _, l := range links {
		require.True(t, walked[l.To.Hash])
		require.True(t, s.seen[l.To.Hash])
	}
}
