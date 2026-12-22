package visorapi

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVhostsWith(t *testing.T) {
	vs := []Vhost{{Name: "blog", Aliases: []string{"blog.example.com"}, ProxyAddr: "a:1"}, {Name: "*", ProxyAddr: "b:1"}}
	out, err := VhostsWith(vs, Vhost{Name: "blog", ProxyAddr: "c:1"})
	require.NoError(t, err)
	require.Equal(t, []Vhost{{Name: "blog", ProxyAddr: "c:1"}, vs[1]}, out)
	require.Equal(t, "a:1", vs[0].ProxyAddr, "the given list is not changed")

	_, err = VhostsWith(vs, Vhost{Name: "news", Aliases: []string{"Blog.Example.com"}})
	require.ErrorContains(t, err, "blog.example.com is already a name of vhost blog")
	for _, name := range []string{"", "a b", "a/b", "http://a", "-a", "a:80"} {
		_, err = VhostsWith(vs, Vhost{Name: name})
		require.Error(t, err, name)
	}

	out, found := VhostsWithout(vs, "blog")
	require.True(t, found)
	require.Equal(t, vs[1:], out)
	_, found = VhostsWithout(vs, "blog.example.com")
	require.False(t, found)
}

func TestVhostProxyAddr(t *testing.T) {
	for in, want := range map[string]string{
		"8092": "127.0.0.1:8092", ":8092": "127.0.0.1:8092", "localhost:80": "localhost:80",
		"192.168.1.20:3000": "192.168.1.20:3000", "[::1]:80": "[::1]:80",
		"": "", "0": "", "host": "", "host:70000": "", "http://host:80": "",
	} {
		got, err := VhostProxyAddr(in)
		require.Equal(t, want, got, in)
		require.Equal(t, want == "", err != nil, in)
	}
}
