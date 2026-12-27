//go:build !js

package cliwisp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOriginCheck(t *testing.T) {
	const listed = "https://next.linuxontab.com"
	for _, c := range []struct {
		name, origin, host string
		values             []string
		allowed            bool
	}{
		{name: "program", host: "127.0.0.1:6001", allowed: true},
		{name: "website", origin: "https://example.com", host: "127.0.0.1:6001"},
		{name: "listed website", origin: listed, host: "127.0.0.1:6001", values: []string{listed + "/"}, allowed: true},
		{name: "other scheme", origin: "http://next.linuxontab.com", host: "127.0.0.1:6001", values: []string{listed}},
		{name: "longer name", origin: listed + ".example.com", host: "127.0.0.1:6001", values: []string{listed}},
		{name: "every website", origin: "https://example.com", host: "127.0.0.1:6001", values: []string{"*"}, allowed: true},
		{name: "local page", origin: "http://localhost:8000", host: "127.0.0.1:6001", allowed: true},
		{name: "local page by address", origin: "http://[::1]:8000", host: "localhost:6001", allowed: true},
		{name: "page of the same LAN host", origin: "http://192.168.1.5", host: "192.168.1.5:6001", allowed: true},
		{name: "page of another LAN host", origin: "http://192.168.1.6", host: "192.168.1.5:6001"},
		{name: "name that points here", origin: "http://example.com:6001", host: "example.com:6001"},
		{name: "localhost in a name", origin: "http://localhost.example.com", host: "127.0.0.1:6001"},
		{name: "page without a website", origin: "null", host: "127.0.0.1:6001"},
	} {
		t.Run(c.name, func(t *testing.T) {
			set, err := originSetParse(c.values)
			if err != nil {
				t.Fatal(err)
			}
			refused := ""
			h := originCheck(set, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), func(origin string) { refused = origin })
			r := httptest.NewRequest(http.MethodGet, "/wisp", nil)
			r.Host = c.host
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if allowed := w.Code == http.StatusOK; allowed != c.allowed {
				t.Errorf("status %d, want allowed %v", w.Code, c.allowed)
			}
			if !c.allowed && refused != c.origin {
				t.Errorf("reported %q, want %q", refused, c.origin)
			}
		})
	}
}

func TestOriginSetParseRefuses(t *testing.T) {
	for _, value := range []string{"next.linuxontab.com", "https://", "https://example.com/page", "null", ""} {
		if _, err := originSetParse([]string{value}); err == nil {
			t.Errorf("--origin %q was taken", value)
		}
	}
}
