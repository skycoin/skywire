package logserver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/accesslog"
	"github.com/skycoin/skywire/pkg/visor/logstore"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Visits to the vhosts and the website are in the runtime log, refused ones
// too, and requests for the visor's own pages are not.
func TestSiteAccessLines(t *testing.T) {
	visorPK, _ := cipher.GenerateKeyPair()
	friend, _ := cipher.GenerateKeyPair()
	stranger, _ := cipher.GenerateKeyPair()
	master := logging.NewMasterLogger()
	master.SetOutput(io.Discard)
	master.SetLevel(logging.InfoLevel)
	store, hook := logstore.MakeStore(300)
	master.AddHook(hook)

	api := New(master.PackageLogger("test"), t.TempDir(), "", nil, nil, &visorconfig.Survey{}, nil)
	api.SetIdentity(visorPK.Hex(), "")
	api.SetAccessLog(accesslog.New(master.PackageLogger(accesslog.Module)))
	api.SetForwardedPortLister(portWhitelist{friend})
	api.SetWebsiteHandler(site("website"))
	api.SetVhosts([]Vhost{
		{Name: "blog", Names: []string{"blog", "blog.example.com"}, Handler: site("blog")},
		{Name: "private", Names: []string{"private"}, Handler: site("private"), Whitelist: []cipher.PubKey{friend}},
		{Name: "landing", Names: []string{"landing"}, VisorPages: true},
		{Name: AnyVhost, Names: []string{AnyVhost}, Handler: site("caddy")},
	})
	var seen int64
	visit := func(host, target string, from cipher.PubKey) []map[string]any {
		req := httptest.NewRequest(http.MethodGet, "http://x"+target, nil)
		req.Host = host
		req.RemoteAddr = from.String() + ":80"
		req = req.WithContext(WithTransportName(req.Context(), "skynet"))
		api.Handler.ServeHTTP(httptest.NewRecorder(), req)
		raw, _, latest := store.GetLogsSince(seen)
		seen = latest
		var out []map[string]any
		for _, r := range raw {
			var m map[string]any
			require.NoError(t, json.Unmarshal([]byte(r), &m))
			out = append(out, m)
		}
		return out
	}
	bare := visorPK.DNSLabel() + ".skynet"

	for _, tc := range []struct {
		host, target string
		from         cipher.PubKey
		msg, vhost   string
	}{
		{"blog.example.com", "/post?id=secret", stranger, "request", "blog"},
		{"landing", "/health", stranger, "request", "landing"},
		{"shop.example.com", "/", stranger, "request", "shop.example.com"},
		{"private", "/", stranger, "refused: not on the whitelist", "private"},
		{"private", "/", friend, "request", "private"},
		{bare, "/page", friend, "request", ""},
		{bare, "/", stranger, "refused: not on the whitelist", ""},
	} {
		got := visit(tc.host, tc.target, tc.from)
		require.Len(t, got, 1, tc.host+tc.target)
		line := got[0]
		require.Equal(t, "forward_access", line["_module"])
		require.Equal(t, tc.msg, line["msg"])
		require.Equal(t, tc.from.Hex(), line["peer"])
		require.Equal(t, "skynet", line["transport"])
		require.InDelta(t, 80, line["port"], 0)
		if tc.vhost == "" {
			require.NotContains(t, line, "vhost")
		} else {
			require.Equal(t, tc.vhost, line["vhost"])
		}
		require.NotContains(t, fmt.Sprint(line), "secret")
	}
	for _, path := range []string{"/health", "/services", "/node-info", "/.skywire/"} {
		require.Empty(t, visit(bare, path, stranger), path)
	}
}
