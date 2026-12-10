package dmsg

import (
	"context"
	"crypto/mldsa"
	"crypto/mlkem"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// pqBindingDisc records the binding of each PUT and refuses PUTs with putErr.
type pqBindingDisc struct {
	disc.APIClient

	mx        sync.Mutex
	selfEntry *disc.Entry
	putErr    error
	bindings  []*pqbinding.Binding
}

func (d *pqBindingDisc) Entry(_ context.Context, _ cipher.PubKey) (*disc.Entry, error) {
	d.mx.Lock()
	defer d.mx.Unlock()
	e := *d.selfEntry
	c := *d.selfEntry.Client
	e.Client = &c
	return &e, nil
}

func (d *pqBindingDisc) PutEntry(_ context.Context, _ cipher.SecKey, e *disc.Entry) error {
	d.mx.Lock()
	defer d.mx.Unlock()
	d.bindings = append(d.bindings, e.PQBinding)
	return d.putErr
}

func (d *pqBindingDisc) puts() []*pqbinding.Binding {
	d.mx.Lock()
	defer d.mx.Unlock()
	return append([]*pqbinding.Binding(nil), d.bindings...)
}

func TestUpdateClientEntry_PublishesPQBindingOnce(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()
	kem, err := mlkem.GenerateKey768()
	require.NoError(t, err)
	dsa, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	b, err := pqbinding.New(sk, kem.EncapsulationKey().Bytes(), dsa.PublicKey().Bytes(), pqbinding.Digest{}, time.Now())
	require.NoError(t, err)

	dc := &pqBindingDisc{selfEntry: disc.NewClientEntry(pk, 1, []cipher.PubKey{srvPK})}
	c := new(EntityCommon)
	c.init(pk, sk, dc, logging.MustGetLogger("test"), time.Minute*5)
	c.sessions[srvPK] = &SessionCommon{rPK: srvPK}
	c.SetPQBinding(b)
	ctx := context.Background()
	done := make(chan struct{})

	// The server set was already published and nothing is due, but the binding
	// has not gone out yet, so one write is forced.
	c.lastPushedSrvPKs = []cipher.PubKey{srvPK}
	c.recordUpdate()
	require.NoError(t, c.updateClientEntry(ctx, done, "visor"))
	require.Len(t, dc.puts(), 1)
	require.Same(t, b, dc.puts()[0])

	require.NoError(t, c.updateClientEntry(ctx, done, "visor"))
	require.Len(t, dc.puts(), 1, "no further write once the binding went out")

	// Discovery refuses the binding: the client stops sending it and the entry
	// keeps registering without it.
	srv2PK, _ := cipher.GenerateKeyPair()
	c.sessions[srv2PK] = &SessionCommon{rPK: srv2PK}
	dc.putErr = disc.ErrPQBindingConflict
	require.ErrorIs(t, c.updateClientEntry(ctx, done, "visor"), disc.ErrPQBindingConflict)
	require.Nil(t, c.PQBinding())

	dc.putErr = nil
	require.NoError(t, c.updateClientEntry(ctx, done, "visor"))
	puts := dc.puts()
	require.Nil(t, puts[len(puts)-1])
}
