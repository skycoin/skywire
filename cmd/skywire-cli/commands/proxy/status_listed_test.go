package skysocksc

import "testing"

func TestProxyStatusListed(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want bool
	}{
		{"skysocks-client", []string{"--addr", ":1080", "--reconnect"}, true},
		{"proxy-2", []string{"app", "skysocks-client", "--srv", "k"}, true},
		{"skychat", []string{"--addr", ":8001"}, false},
	} {
		if got := proxyStatusListed(c.name, c.args); got != c.want {
			t.Errorf("proxyStatusListed(%q, %v) = %v, want %v", c.name, c.args, got, c.want)
		}
	}
}
