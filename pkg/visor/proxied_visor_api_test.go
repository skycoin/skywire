package visor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// subHVAPI records the forwarded app calls of a sub-hypervisor.
type subHVAPI struct {
	visorapi.API
	pk    cipher.PubKey
	added []string
}

func (s *subHVAPI) HVVisorSummary(cipher.PubKey) (*visorapi.Summary, error) {
	return &visorapi.Summary{Overview: &visorapi.Overview{Apps: []*appserver.AppState{{Name: "skysocks"}}}}, nil
}

func (s *subHVAPI) HVAppCatalog(pk cipher.PubKey) ([]visorapi.CatalogEntry, error) {
	s.pk = pk
	return []visorapi.CatalogEntry{{Name: "skysocks"}}, nil
}

func (s *subHVAPI) HVAddApp(pk cipher.PubKey, name, binary string) error {
	s.pk = pk
	s.added = append(s.added, name+"="+binary)
	return nil
}

func TestProxiedVisorAppCalls(t *testing.T) {
	target, _ := cipher.GenerateKeyPair()
	sub := &subHVAPI{}
	p := newProxiedVisorAPI(target, sub)

	cat, err := p.AppCatalog()
	require.NoError(t, err)
	require.Equal(t, "skysocks", cat[0].Name)
	require.Equal(t, target, sub.pk)

	require.NoError(t, p.AddApp("skysocks-2", "skysocks"))
	require.Equal(t, []string{"skysocks-2=skysocks"}, sub.added)

	app, err := p.App("skysocks")
	require.NoError(t, err)
	require.Equal(t, "skysocks", app.Name)
	_, err = p.App("missing")
	require.Error(t, err)
}

// subHVHostStats answers host stats for the visors of a sub-hypervisor.
type subHVHostStats struct {
	visorapi.API
	asked []cipher.PubKey
}

func (s *subHVHostStats) HVHostStats(pk cipher.PubKey) (*visorapi.HostStatsInfo, error) {
	s.asked = append(s.asked, pk)
	return &visorapi.HostStatsInfo{CPUPercent: 42}, nil
}

func TestUI2ResourcesReachSubHypervisorVisors(t *testing.T) {
	hv := newKnownTestHV(t.TempDir())
	subPK, _ := cipher.GenerateKeyPair()
	farPK, _ := cipher.GenerateKeyPair()
	sub := &subHVHostStats{}
	hv.remoteVisors[subPK] = Conn{API: sub}

	api, ok := hv.ui2ResourcesAPI(ui2.Node{PK: farPK.Hex(), Parent: subPK.Hex(), ViaSub: true})
	require.True(t, ok, "a second level visor is reached through its sub-hypervisor")
	st, err := ui2HostStats(api)
	require.NoError(t, err)
	require.Equal(t, 42.0, st.CPUPercent)
	require.Equal(t, []cipher.PubKey{farPK}, sub.asked)

	_, ok = hv.ui2ResourcesAPI(ui2.Node{PK: farPK.Hex()})
	require.False(t, ok, "a visor with no connection and no sub-hypervisor is not asked")
}
