package cliconfig

import (
	"reflect"
	"testing"
)

// TestFlagArgsForSkyenv checks each kind of SKYENV variable maps to the flag form gen
// accepts, and an unknown variable maps to nothing.
func TestFlagArgsForSkyenv(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		want       []string
		ok         bool
	}{
		{"DISABLEPUBLICAUTOCONN", "true", []string{"--autoconn=true"}, true},
		{"DISABLEPUBLICAUTOCONN", "false", []string{"--autoconn=false"}, true},
		{"WSPEERS", "pk@ws://node.local:8000/tp/ws", []string{"--ws-peer", "pk@ws://node.local:8000/tp/ws"}, true},
		{"HYPERVISORPKS", "a,b", []string{"--hvpks", "a,b"}, true},
		{"TRANSPORTPORT", "7777", []string{"--transport-port", "7777"}, true},
		{"REWARDSKYADDR", "2jBbGxZ", []string{"--rewardaddr", "2jBbGxZ"}, true},
		{"LOGLVL", "debug", []string{"--loglvl", "debug"}, true},
		{"NOSUCHKEY", "x", nil, false},
	} {
		got, ok := FlagArgsForSkyenv(tc.key, tc.value)
		if ok != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FlagArgsForSkyenv(%s, %q) = %v, %v; want %v, %v", tc.key, tc.value, got, ok, tc.want, tc.ok)
		}
	}
}

// TestFlagArgsForSkyenvResolvers checks that resolver knobs round-trip through SKYENV, or a
// regen from the conf silently disables the proxy chain.
func TestFlagArgsForSkyenvResolvers(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		want       []string
	}{
		{"DMSGWEB", "true", []string{"--dmsgweb=true"}},
		{"SKYNETWEB", "true", []string{"--skynetweb=true"}},
		{"DMSGWEBUPSTREAM", "127.0.0.1:4446", []string{"--dmsgweb-upstream", "127.0.0.1:4446"}},
		{"SKYNETWEBUPSTREAM", "127.0.0.1:1080", []string{"--skynetweb-upstream", "127.0.0.1:1080"}},
		{"DMSGWEBADDR", "0.0.0.0", []string{"--dmsgweb-addr", "0.0.0.0"}},
		{"SKYNETWEBADDR", "0.0.0.0", []string{"--skynetweb-addr", "0.0.0.0"}},
		{"RESOLVERCA", "/root/.skywire/resolver", []string{"--resolver-ca", "/root/.skywire/resolver"}},
	} {
		got, ok := FlagArgsForSkyenv(tc.key, tc.value)
		if !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FlagArgsForSkyenv(%s, %q) = %v, %v; want %v, true — "+
				"the chain cannot survive a conf round-trip without it",
				tc.key, tc.value, got, ok, tc.want)
		}
	}
}

// TestEveryResolverFlagRoundTrips checks every dmsgweb and skynetweb flag is reachable from
// some SKYENV variable, or it stops surviving a regen.
func TestEveryResolverFlagRoundTrips(t *testing.T) {
	mapped := map[string]bool{}
	for flag := range flagToEnv {
		mapped[flag] = true
	}
	for _, m := range []map[string]string{valueFlagToEnv, intFlagToEnv, arrayFlagToEnv} {
		for flag := range m {
			mapped[flag] = true
		}
	}
	for _, flag := range []string{
		"dmsgweb", "dmsgweb-upstream", "dmsgweb-addr", "dmsgweb-sk",
		"skynetweb", "skynetweb-upstream", "skynetweb-addr", "resolver-ca",
	} {
		if !mapped[flag] {
			t.Errorf("--%s is in no flag↔SKYENV map, so it cannot round-trip through skywire.conf", flag)
		}
	}
}

// The variables for settings that used to exist only in the json.
func TestFlagArgsForSkyenvVisorSettings(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		want       []string
	}{
		{"LOGHOOKLEVEL", "debug", []string{"--log-hook-level", "debug"}},
		{"LOGSERVERADDR", "localhost:8002", []string{"--log-server-addr", "localhost:8002"}},
		{"PTYSSHLISTEN", ":2022", []string{"--pty-ssh-listen", ":2022"}},
		{"PTYPERSIST", "true", []string{"--pty-persist=true"}},
		{"NODMSGSCP", "true", []string{"--no-dmsgscp=true"}},
		{"DMSGSCPROOT", "/srv/scp", []string{"--dmsgscp-root", "/srv/scp"}},
		{"NOSTATS", "true", []string{"--no-stats=true"}},
		{"STATSRETENTION", "60", []string{"--stats-retention", "60"}},
		{"MEMORYLIMIT", "256MiB", []string{"--memory-limit", "256MiB"}},
		{"AUTOCONNMAXTOTAL", "100", []string{"--autoconn-max-total", "100"}},
		{"AUTOCONNSITELINKS", "0", []string{"--autoconn-site-links", "0"}},
		{"AUTOCONNMAXPERTYPE", "sudph=40,webrtc=10", []string{"--autoconn-max-per-type", "sudph=40,webrtc=10"}},
	} {
		got, ok := FlagArgsForSkyenv(tc.key, tc.value)
		if !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FlagArgsForSkyenv(%s, %q) = %v, %v; want %v", tc.key, tc.value, got, ok, tc.want)
		}
	}
}

// TestSkyenvMapsNameGenFlags checks every flag the SKYENV maps name is a gen flag, since gen
// rejects an unknown one and the whole autoconfig run fails.
func TestSkyenvMapsNameGenFlags(t *testing.T) {
	for _, m := range []map[string]string{flagToEnv, valueFlagToEnv, intFlagToEnv, arrayFlagToEnv} {
		for flag := range m {
			if genConfigCmd.Flags().Lookup(flag) == nil {
				t.Errorf("--%s is not a config gen flag", flag)
			}
		}
	}
}
