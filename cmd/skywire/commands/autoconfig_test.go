package commands

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
)

// TestResolveConfig_ImplicitPkgEnvFallbackUnderRoot pins that root with a silent conf
// resolves to pkgEnv, which generateConfig's -p relies on (dpkg-100 failure).
func TestResolveConfig_ImplicitPkgEnvFallbackUnderRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to exercise the euid==0 fallback")
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "skywire.conf")
	// Both PKGENV and USRENV commented — the historical default.
	body := "# PKGENV=true\n# USRENV=true\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	t.Setenv("SKYENV", conf)

	r := resolveConfig()
	if !r.pkgEnv {
		t.Errorf("pkgEnv = false, want true under root with silent conf")
	}
	if r.usrEnv {
		t.Errorf("usrEnv = true, want false under root with silent conf")
	}
	if !strings.Contains(r.configPath, "/opt/skywire") {
		t.Errorf("configPath = %q, want /opt/skywire/... under pkgEnv", r.configPath)
	}
}

// TestResolveConfig_ExplicitUsrEnvHonored checks the env file still wins for root
// operators who want USRENV.
func TestResolveConfig_ExplicitUsrEnvHonored(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "skywire.conf")
	if err := os.WriteFile(conf, []byte("USRENV=true\n"), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	t.Setenv("SKYENV", conf)

	r := resolveConfig()
	if !r.usrEnv {
		t.Errorf("usrEnv = false, want true when conf has USRENV=true")
	}
	if r.pkgEnv {
		t.Errorf("pkgEnv = true, want false when conf has only USRENV=true")
	}
}

// TestCollectSkyenvEdits_InVisorDmsgServer checks flags produce conf lines for the dmsg
// server (#4792) and desk address, plus TRANSPORTPORT which the server shares.
func TestCollectSkyenvEdits_InVisorDmsgServer(t *testing.T) {
	restore := autoconfigVals
	t.Cleanup(func() { autoconfigVals = restore })
	autoconfigVals = autoconfigcmd.Values{}
	cmd := autoconfigcmd.New(&autoconfigVals)

	if err := cmd.ParseFlags([]string{
		"--dmsg-server",
		"--dmsg-server-public", "1.2.3.4:30084",
		"--transport-port", "30084",
		"--hvdeskaddr", ":8010",
		"--ishv",
	}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}

	got := map[string]string{}
	for _, e := range collectSkyenvEdits(cmd) {
		got[e.Key] = e.Value
	}
	for key, want := range map[string]string{
		"DMSGSERVER":       "true",
		"DMSGSERVERPUBLIC": "'1.2.3.4:30084'",
		"TRANSPORTPORT":    "30084",
		"HVDESKADDR":       "':8010'",
		"ISHYPERVISOR":     "true",
	} {
		if got[key] != want {
			t.Errorf("%s = %q; want %q", key, got[key], want)
		}
	}

	// And the edits land in the file the way the template expects:
	// the commented template line is replaced in place, not appended.
	dir := t.TempDir()
	conf := filepath.Join(dir, "skywire.conf")
	body := "#DMSGSERVER=true\n#DMSGSERVERPUBLIC='1.2.3.4:30084'\n#TRANSPORTPORT=0\n#HVDESKADDR=':8010'\n#ISHYPERVISOR=true\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	if err := updateSkyenvFile(conf, collectSkyenvEdits(cmd)); err != nil {
		t.Fatalf("updateSkyenvFile: %v", err)
	}
	out, err := os.ReadFile(conf) //nolint:gosec // test-owned temp path
	if err != nil {
		t.Fatalf("read conf: %v", err)
	}
	for _, want := range []string{
		"\nDMSGSERVER=true\n",
		"\nDMSGSERVERPUBLIC='1.2.3.4:30084'\n",
		"\nTRANSPORTPORT=30084\n",
		"\nHVDESKADDR=':8010'\n",
	} {
		if !strings.Contains("\n"+string(out), want) {
			t.Errorf("generated skywire.conf missing %q; got:\n%s", want, out)
		}
	}
}

// TestCollectSkyenvEdits_DmsgServerModesAreDistinct checks that DMSGSERVERCONF (own key)
// does not imply DMSGSERVER (visor key).
func TestCollectSkyenvEdits_DmsgServerModesAreDistinct(t *testing.T) {
	restore := autoconfigVals
	t.Cleanup(func() { autoconfigVals = restore })
	autoconfigVals = autoconfigcmd.Values{}
	cmd := autoconfigcmd.New(&autoconfigVals)

	if err := cmd.ParseFlags([]string{"--dmsg-server-conf", "/etc/skywire-dmsg.json"}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	got := map[string]string{}
	for _, e := range collectSkyenvEdits(cmd) {
		got[e.Key] = e.Value
	}
	if got["DMSGSERVERCONF"] != "'/etc/skywire-dmsg.json'" {
		t.Errorf("DMSGSERVERCONF = %q; want %q", got["DMSGSERVERCONF"], "'/etc/skywire-dmsg.json'")
	}
	if _, ok := got["DMSGSERVER"]; ok {
		t.Errorf("--dmsg-server-conf should not write DMSGSERVER; got %q", got["DMSGSERVER"])
	}
}

// TestCollectSkyenvEdits_NoDmsgServerWritesFalse asserts the negation
// flag turns the knob off rather than on — the classic Negate bug.
func TestCollectSkyenvEdits_NoDmsgServerWritesFalse(t *testing.T) {
	restore := autoconfigVals
	t.Cleanup(func() { autoconfigVals = restore })
	autoconfigVals = autoconfigcmd.Values{}
	cmd := autoconfigcmd.New(&autoconfigVals)

	if err := cmd.ParseFlags([]string{"--no-dmsg-server"}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	got := map[string]string{}
	for _, e := range collectSkyenvEdits(cmd) {
		got[e.Key] = e.Value
	}
	if got["DMSGSERVER"] != "false" {
		t.Errorf("DMSGSERVER = %q; want %q", got["DMSGSERVER"], "false")
	}
}

// TestResolveConfig_OutputOverridesModePath checks that OUTPUT in the skyenv file, not
// the mode default, is the config autoconfig generates and checks.
func TestResolveConfig_OutputOverridesModePath(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "skywire.conf")
	out := filepath.Join(dir, "visor.json")
	body := "USRENV=true\nOUTPUT='" + out + "'\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	t.Setenv("SKYENV", conf)

	r := resolveConfig()
	if !r.outputSet {
		t.Fatalf("outputSet = false, want true when OUTPUT is set")
	}
	if r.configPath != out {
		t.Errorf("configPath = %q, want %q", r.configPath, out)
	}
	// OUTPUT says where the JSON lives, not who runs the service.
	if !r.useUserUnit {
		t.Errorf("useUserUnit = false, want true (USRENV=true)")
	}
}

// TestResolveConfig_RelativeOutputResolvesAgainstCwd checks a relative OUTPUT resolves
// against the cwd, as `config gen -o` does.
func TestResolveConfig_RelativeOutputResolvesAgainstCwd(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "skywire.conf")
	if err := os.WriteFile(conf, []byte("USRENV=true\nOUTPUT='./skywire-config.json'\n"), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	t.Setenv("SKYENV", conf)

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	want := filepath.Join(cwd, "skywire-config.json")

	r := resolveConfig()
	if r.configPath != want {
		t.Errorf("configPath = %q, want %q (cwd-relative, not conf-dir-relative)", r.configPath, want)
	}
	if r.configPath == filepath.Join(dir, "skywire-config.json") {
		t.Errorf("configPath resolved against the skyenv file's directory; the rule is cwd")
	}
}

// TestResolveConfig_MissingSkyenvIsFlagged checks a missing SKYENV file is recorded, as
// the parser would silently use all defaults.
func TestResolveConfig_MissingSkyenvIsFlagged(t *testing.T) {
	t.Setenv("SKYENV", filepath.Join(t.TempDir(), "does-not-exist.conf"))
	if r := resolveConfig(); !r.skyenvMissing {
		t.Errorf("skyenvMissing = false, want true for a SKYENV that does not exist")
	}
}

// TestBuildGenArgs_OutputPinsDashO checks OUTPUT gives -o without -u or -p, since -u
// forces the local hypervisor on.
func TestBuildGenArgs_OutputPinsDashO(t *testing.T) {
	out := filepath.Join(t.TempDir(), "visor.json")
	r := resolvedConfig{usrEnv: true, useUserUnit: true, outputSet: true, configPath: out}

	args, printable := buildGenArgs(r, "1", nil)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-o "+out) {
		t.Errorf("args = %v, want -o %s", args, out)
	}
	for _, unwanted := range []string{"-u", "-p"} {
		for _, a := range args {
			if a == unwanted {
				t.Errorf("args = %v, must not carry %s alongside -o", args, unwanted)
			}
		}
	}
	if !strings.Contains(strings.Join(printable, " "), "-o "+out) {
		t.Errorf("printable args = %v, want the -o the operator can paste", printable)
	}
}

// TestBuildGenArgs_NoOutputKeepsModeFlag checks that without OUTPUT, -u or -p still pins
// the write target.
func TestBuildGenArgs_NoOutputKeepsModeFlag(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    resolvedConfig
		want string
	}{
		{"usrEnv", resolvedConfig{usrEnv: true}, "-u"},
		{"pkgEnv", resolvedConfig{pkgEnv: true}, "-p"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, _ := buildGenArgs(tc.r, "1", nil)
			found := false
			for _, a := range args {
				if a == tc.want {
					found = true
				}
				if a == "-o" {
					t.Errorf("args = %v, must not pass -o without OUTPUT", args)
				}
			}
			if !found {
				t.Errorf("args = %v, want %s", args, tc.want)
			}
		})
	}
}

// TestCollectSkyenvEdits_ClearsAttachFlags checks an unattached desk boot undoes an
// attached one, with autoconn false and no WebSocket peers.
func TestCollectSkyenvEdits_ClearsAttachFlags(t *testing.T) {
	restore := autoconfigVals
	t.Cleanup(func() { autoconfigVals = restore })
	autoconfigVals = autoconfigcmd.Values{}
	cmd := autoconfigcmd.New(&autoconfigVals)

	if err := cmd.ParseFlags([]string{"--ishv", "--disable-public-autoconn=false", "--ws-peer="}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	got := map[string]string{}
	for _, e := range collectSkyenvEdits(cmd) {
		got[e.Key] = e.Value
	}
	if got["DISABLEPUBLICAUTOCONN"] != "false" {
		t.Errorf("DISABLEPUBLICAUTOCONN = %q; want %q", got["DISABLEPUBLICAUTOCONN"], "false")
	}
	if got["WSPEERS"] != "('')" {
		t.Errorf("WSPEERS = %q; want %q", got["WSPEERS"], "('')")
	}
}

func TestHypervisorUIHost(t *testing.T) {
	cases := []struct {
		addr          string
		localHost     string
		allInterfaces bool
		loopback      bool
	}{
		{"127.0.0.1:8000", "127.0.0.1", false, true},
		{"localhost:8000", "127.0.0.1", false, true},
		{"[::1]:8000", "127.0.0.1", false, true},
		{":8000", "127.0.0.1", true, false},
		{"0.0.0.0:8000", "127.0.0.1", true, false},
		{"[::]:8000", "127.0.0.1", true, false},
		{"192.168.1.5:8000", "192.168.1.5", false, false},
	}
	for _, c := range cases {
		localHost, allInterfaces, loopback := hypervisorUIHost(c.addr)
		if localHost != c.localHost || allInterfaces != c.allInterfaces || loopback != c.loopback {
			t.Errorf("hypervisorUIHost(%q) = %q, %v, %v; want %q, %v, %v", c.addr, localHost, allInterfaces, loopback, c.localHost, c.allInterfaces, c.loopback)
		}
	}
}

// TestBuildGenArgs_HypervisorFromConf: skywire.conf decides on the hypervisor, and
// without a setting there a new install gets it.
func TestBuildGenArgs_HypervisorFromConf(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "skywire.conf")
	for setting, want := range map[string]string{
		"ISHYPERVISOR=false\n":  "--ishv=false",
		"ISHYPERVISOR=true\n":   "--ishv=true",
		"#ISHYPERVISOR=false\n": "-i",
	} {
		if err := os.WriteFile(conf, []byte(setting), 0o600); err != nil {
			t.Fatal(err)
		}
		args, _ := buildGenArgs(resolvedConfig{skyenvPath: conf, usrEnv: true, configPath: filepath.Join(dir, "none.json")}, "", nil)
		if !slices.Contains(args, want) {
			t.Errorf("%q: args = %v, want %s", setting, args, want)
		}
	}
}
