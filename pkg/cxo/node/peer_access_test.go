package node

import (
	"errors"
	"testing"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cxo/node/msg"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// TestReadsNeedPermission: a peer that may not subscribe may not read either,
// and stating the id of a listed node does not help.
func TestReadsNeedPermission(t *testing.T) {
	member, stranger := getTestNodeNotListen("member"), getTestNodeNotListen("stranger")
	defer member.Close()   //nolint:errcheck
	defer stranger.Close() //nolint:errcheck

	conf := getTestConfig("publisher")
	conf.OnSubscribeRemote = func(c *Conn, _ cipher.PubKey) error {
		if c.PeerKeyProven() != member.ID() {
			return errors.New("refused")
		}
		return nil
	}
	pub, err := NewNode(conf)
	require.NoError(t, err)
	defer pub.Close() //nolint:errcheck

	pk, sk := cipher.GenerateKeyPair()
	require.NoError(t, pub.Share(pk))
	up, err := pub.Container().Unpack(sk, getTestRegistry())
	require.NoError(t, err)
	r := &registry.Root{Pub: pk, Nonce: 1}
	r.Refs = append(r.Refs, dynamicByValue(t, up, "test.User", User{"Alice", 19, nil}))
	require.NoError(t, pub.Container().Save(up, r))
	key := r.Refs[0].Hash

	refused := func(c *Conn, m msg.Msg) bool {
		reply, err := c.sendRequest(m)
		_, failed := reply.(*msg.Err)
		return err != nil || failed
	}
	mc, err := member.TCP().Connect(pub.TCP().Address())
	require.NoError(t, err)
	require.True(t, refused(mc, &msg.RqObject{Key: key}), "an object before any feed was permitted")
	require.False(t, refused(mc, &msg.RqPreview{Feed: pk}))
	require.False(t, refused(mc, &msg.RqObject{Key: key}))

	stranger.TCP() // takes the real key for its transport
	real := stranger.idpk
	stranger.idpk = member.ID()
	_, err = stranger.TCP().Connect(pub.TCP().Address())
	require.Error(t, err, "the id of a connected node")
	require.True(t, connIsAlive(mc), "the member was pushed out")

	stranger.idpk = real
	sc, err := stranger.TCP().Connect(pub.TCP().Address())
	require.NoError(t, err)
	for _, m := range []msg.Msg{&msg.RqPreview{Feed: pk}, &msg.RqDelta{Feed: pk, Nonce: 1}, &msg.RqObject{Key: key}} {
		require.True(t, refused(sc, m), "%T", m)
	}
	require.Error(t, sc.Subscribe(pk))
}

// TestHeadsPerFeedLimit: the oldest head goes when a feed has too many.
func TestHeadsPerFeedLimit(t *testing.T) {
	n := getTestNodeNotListen("heads")
	defer n.Close() //nolint:errcheck
	n.config.MaxHeads = 3
	pk, _ := cipher.GenerateKeyPair()
	nf := newNodeFeed(n.fs, pk)
	other := getTestNode("other")
	defer other.Close() //nolint:errcheck
	c, err := n.TCP().Connect(other.TCP().Address())
	require.NoError(t, err)
	nf.addConn(c)
	for nonce := uint64(1); nonce <= 5; nonce++ {
		nf.receivedRoot(connRoot{c, &registry.Root{Pub: pk, Nonce: nonce}})
	}
	require.Len(t, nf.hs, 3)
	require.Equal(t, []uint64{3, 4, 5}, nf.ho)
}
