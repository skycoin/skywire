package store

import "testing"

func TestVisorVersionValid(t *testing.T) {
	for v, want := range map[string]bool{
		"": true, "v1.3.138": true, "v1.3.138-12-gd1d874e9c": true, "v1.3.139-0.20261225001122-788bc5138637+dirty": true,
		"<b>v1</b>": false, "v1 2": false, "v1\n": false,
	} {
		if got := visorVersionValid(v); got != want {
			t.Errorf("%q: got %v, want %v", v, got, want)
		}
	}
}
