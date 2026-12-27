package visor

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// skyenvProbe is a value config gen accepts for one skywire.conf variable and
// that differs from its default, with the variables it only works beside.
type skyenvProbe struct {
	value string
	needs []string
}

const probePK = "02b33c132f0d1d0b23e2834c9afec1d0d155bab0aef45abea3b2d6b7b8598362e7"

// skyenvProbes gives every skywire.conf variable config gen reads a test value.
var skyenvProbes = map[string]skyenvProbe{
	"ADDVPNPK":              {value: "'" + probePK + "'"},
	"ALERTEMAIL":            {value: "'ops@example.com'"},
	"ARTRANSPORTLIMIT":      {value: "-1"},
	"AUTOCONNMAXPERTYPE":    {value: "'sudph=40'"},
	"AUTOCONNMAXTOTAL":      {value: "80"},
	"AUTOCONNSITELINKS":     {value: "3"},
	"BINPATH":               {value: "'/srv/apps'"},
	"CALCULATEROUTES":       {value: "true"},
	"DISABLEPUBLICAUTOCONN": {value: "true"},
	"DISPLAYNODEIP":         {value: "true"},
	"DMSGPTYPKS":            {value: "('" + probePK + "')"},
	"DMSGRELAYADDR":         {value: "'127.0.0.1:7999'", needs: []string{"DMSGRELAYKEYS='" + probePK + "'"}},
	"DMSGRELAYKEYS":         {value: "'" + probePK + "'"},
	"DMSGSERVER":            {value: "true"},
	"DMSGSERVERPUBLIC":      {value: "'203.0.113.5:7777'", needs: []string{"DMSGSERVER=true"}},
	"DMSGWEB":               {value: "true"},
	"DMSGWEBADDR":           {value: "'0.0.0.0'", needs: []string{"DMSGWEB=true"}},
	"DMSGWEBUPSTREAM":       {value: "'127.0.0.1:1081'", needs: []string{"DMSGWEB=true"}},
	"ENABLEPKENDPOINT":      {value: "true"},
	"FLIGHTRECORDER":        {value: "true"},
	"HVAUTH":                {value: "false", needs: []string{"ISHYPERVISOR=true"}},
	"HVDESKADDR":            {value: "'127.0.0.1:8099'"},
	"HVHTTPADDR":            {value: "'127.0.0.1:8098'"},
	"HVUIDISABLE":           {value: "true"},
	"HYPERVISORPKS":         {value: "('" + probePK + "')"},
	"ISHYPERVISOR":          {value: "true"},
	"LANDMSGPORT":           {value: "7300", needs: []string{"ISHYPERVISOR=true"}},
	"LANDMSGPUBLIC":         {value: "'192.168.1.5:7300'", needs: []string{"ISHYPERVISOR=true"}},
	"LOGLVL":                {value: "'debug'"},
	"MAXTRANSPORTS":         {value: "100", needs: []string{"VISORISPUBLIC=true"}},
	"MEMORYLIMIT":           {value: "'256MiB'"},
	"MINDMSGSESS":           {value: "5"},
	"MINHOPS":               {value: "3"},
	"MUXFEC":                {value: "true"},
	"NODIRECTTRANSPORTS":    {value: "true"},
	"NODMSGRELAY":           {value: "true"},
	"POLICYPERDIAL":         {value: "'preset:adaptive'"},
	"PROXYCLIENTPK":         {value: "'" + probePK + "'"},
	"PROXYSERVER":           {value: "false", needs: []string{"PROXYSERVER=true"}},
	"PROXYSERVERWL":         {value: "('" + probePK + "')"},
	"PTYRPCEXEC":            {value: "true"},
	"REGTIMEOUT":            {value: "'7m'", needs: []string{"VISORISPUBLIC=true"}},
	"RESOLVERS":             {value: "('dmsg:4447;name=lan')"},
	"REWARDSKYADDR":         {value: "'2jBbGxZRGoQG1mqhPBnXnLTxK6oxsTf8os6'"},
	"ROUTESETUPPKS":         {value: "('" + probePK + "')"},
	"SHUTDOWNTIMEOUT":       {value: "'17s'"},
	"SKYCHAT":               {value: "false", needs: []string{"SKYCHAT=true"}},
	"SKYCHATADDR":           {value: "'127.0.0.1:8091'"},
	"SKYCHATPAIR":           {value: "false"},
	"SKYCHATPORTLESS":       {value: "true"},
	"SKYCOIND":              {value: "true", needs: []string{"EXTERNALAPPS=true", "SKYCOIND=false"}},
	"SKYCOIND_API_SETS":     {value: "'READ'", needs: []string{"EXTERNALAPPS=true", "SKYCOIND=true"}},
	"SKYCOIND_FIBER_TOML":   {value: "'/srv/fiber.toml'", needs: []string{"EXTERNALAPPS=true", "SKYCOIND=true"}},
	"SKYCOIND_USER":         {value: "'coin'", needs: []string{"EXTERNALAPPS=true", "SKYCOIND=true"}},
	"SKYCOINWEB":            {value: "true", needs: []string{"SKYCOINWEB=false"}},
	"SKYCOINWEBADDR":        {value: "'127.0.0.1:8092'"},
	"SKYCOINWEBELECTRUM":    {value: "'none'"},
	"SKYCOINWEBNODES":       {value: "('http://127.0.0.1:6420')"},
	"SKYCOINWEBUSER":        {value: "'web'"},
	"SKYCOINWEBWALLET":      {value: "'/srv/wallet'"},
	"SKYMAILBRIDGE":         {value: "true"},
	"SKYNETWEB":             {value: "true"},
	"SKYNETWEBADDR":         {value: "'0.0.0.0'", needs: []string{"SKYNETWEB=true"}},
	"SKYNETWEBUPSTREAM":     {value: "'127.0.0.1:1082'", needs: []string{"SKYNETWEB=true"}},
	"STARTPROXYCLIENT":      {value: "true", needs: []string{"STARTPROXYCLIENT=false"}},
	"STCPRPORT":             {value: "7101"},
	"STUNSERVERS":           {value: "('stun.example.com:3478')"},
	"SUDPHPORT":             {value: "7102"},
	"SURVEYPKS":             {value: "('" + probePK + "')"},
	"TPSETUPPKS":            {value: "('" + probePK + "')"},
	"TRANSPORTPORT":         {value: "7777"},
	"VISORISPUBLIC":         {value: "true"},
	"VPNKS":                 {value: "'true'"},
	"VPNROUTER":             {value: "true", needs: []string{"VPNROUTER=false"}},
	"VPNROUTERBAND":         {value: "'5'", needs: []string{"VPNROUTER=true", "VPNROUTERWIFI=true"}},
	"VPNROUTERCHANNEL":      {value: "36", needs: []string{"VPNROUTER=true", "VPNROUTERWIFI=true"}},
	"VPNROUTERCOUNTRY":      {value: "'DE'", needs: []string{"VPNROUTER=true", "VPNROUTERWIFI=true"}},
	"VPNROUTERLANIFC":       {value: "'eth9'", needs: []string{"VPNROUTER=true"}},
	"VPNROUTERMESHGW":       {value: "true", needs: []string{"VPNROUTER=true"}},
	"VPNROUTERMESHGWCIDR":   {value: "'10.99.0.0/16'", needs: []string{"VPNROUTER=true", "VPNROUTERMESHGW=true"}},
	"VPNROUTERMESHTLS":      {value: "true", needs: []string{"VPNROUTER=true", "VPNROUTERMESHGW=true"}},
	"VPNROUTEROPEN":         {value: "true", needs: []string{"VPNROUTER=true", "VPNROUTERWIFI=true"}},
	"VPNROUTERPASSPHRASE":   {value: "'secretpass'", needs: []string{"VPNROUTER=true", "VPNROUTERWIFI=true"}},
	"VPNROUTERSSID":         {value: "'meshnet'", needs: []string{"VPNROUTER=true", "VPNROUTERWIFI=true"}},
	"VPNROUTERSUBNET":       {value: "'10.98.0.1/24'", needs: []string{"VPNROUTER=true"}},
	"VPNROUTERWIFI":         {value: "true", needs: []string{"VPNROUTER=true"}},
	"VPNSERVER":             {value: "false", needs: []string{"VPNSERVER=true"}},
	"VPNSERVERWL":           {value: "('" + probePK + "')"},
	"VPNSEVERNETIFC":        {value: "'eth8'"},
	"VPNSEVERSECURE":        {value: "'true'"},
	"WISPSOCKS":             {value: "'127.0.0.1:1083'"},
	"WSPEERS":               {value: "('" + probePK + "@ws://node.local:8000/tp/ws')"},
}

// skyenvUnprobed are variables the round trip does not cover, and why.
var skyenvUnprobed = map[string]string{
	"SK":                  "the visor's identity, which config set refuses",
	"DMSGWEBSK":           "a secret key, which config set refuses",
	"DMSGSERVERS":         "dmsg.servers, which config set refuses",
	"VERSION":             "a test override of the version string, not a setting",
	"SVCCONFADDR":         "picks the deployment, whose service URLs config gen rewrites on purpose",
	"SVCCONF":             "names a services file, whose service URLs config gen rewrites on purpose",
	"SKYDEPLOY":           "names a services file, whose service URLs config gen rewrites on purpose",
	"DEPLOYMENT":          "runs a whole deployment, built from the host name on every gen",
	"DEPLOYMENTREDIS":     "part of DEPLOYMENT",
	"DEPLOYMENTWSSSUFFIX": "part of DEPLOYMENT",
	"DMSGSERVERCONF":      "names a dmsg server config file",
	"SKYCOIND_INSTANCES":  "replaces the skycoin daemon app with one app per instance; added apps are kept as custom apps",
	"SKYCOIND_FLAGS":      "applies only to SKYCOIND_INSTANCES apps",
}

// skyenvRemovalUnprobed are variables whose value is not taken back from skywire.conf in the
// same form when it is removed at runtime, and why.
var skyenvRemovalUnprobed = map[string]string{
	"RESOLVERS":           "an empty list is not written to skywire.conf",
	"SKYCOIND_FIBER_TOML": "the environment of an app is not written to skywire.conf",
	"VPNROUTERPASSPHRASE": "a secret, which is not written to skywire.conf",
	"VPNSEVERSECURE":      "comes back as --secure, which is the default without the flag",
}

// configNoise are paths that differ between two runs of config gen with the
// same input: fresh keys and cookie secrets.
func configNoise(path string) bool {
	for _, seg := range strings.Split(path, ".") {
		name, _, _ := strings.Cut(seg, "[")
		if secretConfigSeg(name) {
			return true
		}
	}
	return path == "skyenv" || strings.HasPrefix(path, "hypervisor.cookies")
}

// TestEverySkyenvVariableIsProbed. A new skywire.conf variable needs a probe,
// or the round trip below cannot tell whether a live change to it survives.
func TestEverySkyenvVariableIsProbed(t *testing.T) {
	for _, m := range autoconfigcmd.EnvMap() {
		_, probed := skyenvProbes[m.Key]
		_, skipped := skyenvUnprobed[m.Key]
		if !probed && !skipped {
			t.Errorf("%s has no entry in skyenvProbes", m.Key)
		}
	}
}

// configDeploymentLists come from the deployment and are replaced by config refresh.
// Operator keys belong in the user_ lists.
var configDeploymentLists = map[string]bool{
	"survey_whitelist":          true,
	"routing.route_setup_nodes": true,
	"transport.transport_setup": true,
}

// configOnlyProbes are settings with no skywire.conf variable that config
// gen keeps from the old config, with a value to set.
var configOnlyProbes = map[string]string{
	"user_survey_whitelist":                    `["` + probePK + `"]`,
	"routing.user_route_setup_nodes":           `["` + probePK + `"]`,
	"transport.user_transport_setup":           `["` + probePK + `"]`,
	"transport.tcp_notsent_lowat":              `16384`,
	"transport.network_watch_interval":         `"30s"`,
	"launcher.apps[vpn-client].routing_policy": `"preset:adaptive"`,
	"persistent_transports":                    `[{"pk":"` + probePK + `","type":"stcpr"}]`,
}

// TestRuntimeChangesSurviveAutoconfig checks that every skywire.conf-fed path set at runtime
// survives the upgrade regeneration (#6628).
func TestRuntimeChangesSurviveAutoconfig(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the skywire binary")
	}
	if runtime.GOOS != "linux" {
		t.Skip("config gen round trip is only checked on linux")
	}
	bin := buildSkywire(t)

	keys := make([]string, 0, len(skyenvProbes))
	for k := range skyenvProbes {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, key := range keys {
		probe := skyenvProbes[key]
		unset := strings.Join(probe.needs, "\n") + "\n"
		set := unset + key + "=" + probe.value + "\n"
		roundTrip := func(t *testing.T, baseEnv, probeEnv string) {
			dir := t.TempDir()
			envPath := filepath.Join(dir, "skywire.conf")
			require.NoError(t, os.WriteFile(envPath, []byte(baseEnv), 0o600))
			probeEnvPath := filepath.Join(dir, "probe.conf")
			require.NoError(t, os.WriteFile(probeEnvPath, []byte(probeEnv), 0o600))

			confPath := filepath.Join(dir, "skywire.json")
			base := generatedConfig(t, bin, envPath, confPath)
			again := generatedConfig(t, bin, envPath, filepath.Join(dir, "again.json"))
			want := generatedConfig(t, bin, probeEnvPath, filepath.Join(dir, "probe.json"))
			wantJSON := configJSON(t, want)
			noise := configPathsDiffering(configJSON(t, base), configJSON(t, again), "")
			var paths []string
			for _, p := range configPathsDiffering(configJSON(t, base), wantJSON, "") {
				if !configNoise(p) && !slices.Contains(noise, p) {
					paths = append(paths, p)
				}
			}
			require.NotEmpty(t, paths, "%s=%s changes nothing config gen writes; give it a value that does", key, probe.value)

			v := &Visor{conf: base, log: logging.MustGetLogger("test")}
			v.watchSkyenv()
			for _, p := range paths {
				require.NoError(t, configPathCopy(base, want, p), p)
			}
			require.NoError(t, base.Flush())

			afterJSON := configJSON(t, regeneratedConfig(t, bin, envPath, confPath))
			for _, p := range paths {
				if configDeploymentLists[p] {
					continue
				}
				got, wantVal := configJSONAt(afterJSON, p), configJSONAt(wantJSON, p)
				if !bytes.Equal(got, wantVal) {
					t.Errorf("%s (from %s) set at runtime is lost on the next autoconfig: got %s, want %s", p, key, got, wantVal)
				}
			}
		}
		t.Run(key, func(t *testing.T) { roundTrip(t, unset, set) })
		if _, skipped := skyenvRemovalUnprobed[key]; !skipped {
			t.Run(key+"/removed", func(t *testing.T) { roundTrip(t, set, unset) })
		}
	}

	for path, raw := range configOnlyProbes {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			envPath := filepath.Join(dir, "skywire.conf")
			require.NoError(t, os.WriteFile(envPath, nil, 0o600))
			confPath := filepath.Join(dir, "skywire.json")
			base := generatedConfig(t, bin, envPath, confPath)
			tgt, err := resolveConfigTarget(reflect.ValueOf(base).Elem(), path)
			require.NoError(t, err)
			nv, err := decodeConfigValue(tgt.typ, json.RawMessage(raw))
			require.NoError(t, err)
			tgt.set(nv)
			require.NoError(t, base.Flush())
			want := configJSONAt(configJSON(t, base), path)

			got := configJSONAt(configJSON(t, regeneratedConfig(t, bin, envPath, confPath)), path)
			require.Equal(t, string(want), string(got), "%s set at runtime is lost on the next autoconfig", path)
		})
	}
}

func generatedConfig(t *testing.T, bin, envPath, confPath string) *visorconfig.V1 {
	t.Helper()
	runConfigGen(t, bin, envPath, "-o", confPath)
	c, err := visorconfig.ReadFile(confPath)
	require.NoError(t, err)
	return c
}

func regeneratedConfig(t *testing.T, bin, envPath, confPath string) *visorconfig.V1 {
	t.Helper()
	runConfigGen(t, bin, envPath, "-r", "-o", confPath)
	c, err := visorconfig.ReadFile(confPath)
	require.NoError(t, err)
	return c
}

func buildSkywire(t *testing.T) string {
	t.Helper()
	if bin := os.Getenv("SKYWIRE_TEST_BIN"); bin != "" {
		return bin
	}
	bin := filepath.Join(t.TempDir(), "skywire")
	cmd := exec.Command("go", "build", "-tags", "withoutsystray withoutgotop", "-o", bin, ".") //nolint:gosec
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return bin
}

func runConfigGen(t *testing.T, bin, envPath string, args ...string) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"cli", "config", "gen", "--nofetch"}, args...)...) //nolint:gosec
	cmd.Dir = filepath.Dir(envPath)
	cmd.Env = append(os.Environ(), "SKYENV="+envPath, "QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING=true")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func configJSON(t *testing.T, c *visorconfig.V1) map[string]any {
	t.Helper()
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	return m
}

// configPathsDiffering lists differing paths in config set syntax, naming launcher apps.
func configPathsDiffering(a, b map[string]any, prefix string) []string {
	var out []string
	names := map[string]bool{}
	for k := range a {
		names[k] = true
	}
	for k := range b {
		names[k] = true
	}
	for k := range names {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		av, bv := a[k], b[k]
		if path == "launcher.apps" {
			if apps := appPathsDiffering(av, bv); apps != nil {
				out = append(out, apps...)
				continue
			}
		}
		am, aBlock := av.(map[string]any)
		bm, bBlock := bv.(map[string]any)
		if aBlock && bBlock && !configPathIsMap(path) {
			out = append(out, configPathsDiffering(am, bm, path)...)
			continue
		}
		if !jsonValuesEqual(av, bv) {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// appPathsDiffering compares the launcher apps by name. It returns nil when
// the two lists do not hold the same apps, so the caller compares the list.
func appPathsDiffering(a, b any) []string {
	byName := func(v any) map[string]map[string]any {
		list, _ := v.([]any) //nolint:errcheck
		m := map[string]map[string]any{}
		for _, e := range list {
			app, _ := e.(map[string]any)    //nolint:errcheck
			name, _ := app["name"].(string) //nolint:errcheck
			m[name] = app
		}
		return m
	}
	am, bm := byName(a), byName(b)
	if len(am) != len(bm) {
		return nil
	}
	out := []string{}
	for name, app := range am {
		other, ok := bm[name]
		if !ok {
			return nil
		}
		for k := range mergedKeys(app, other) {
			if !jsonValuesEqual(app[k], other[k]) {
				out = append(out, "launcher.apps["+name+"]."+k)
			}
		}
	}
	return out
}

func mergedKeys(a, b map[string]any) map[string]bool {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	return keys
}

func configPathIsMap(path string) bool {
	t := configFieldType(reflect.TypeFor[visorconfig.V1](), path)
	return t != nil && t.Kind() == reflect.Map
}

func jsonValuesEqual(a, b any) bool {
	ra, _ := json.Marshal(a) //nolint:errcheck
	rb, _ := json.Marshal(b) //nolint:errcheck
	return bytes.Equal(ra, rb)
}

// configJSONAt is the JSON of the value at a path from configPathsDiffering,
// or null when it is absent.
func configJSONAt(m map[string]any, path string) json.RawMessage {
	var cur any = m
	for _, seg := range strings.Split(path, ".") {
		name, app, indexed := strings.Cut(seg, "[")
		obj, _ := cur.(map[string]any) //nolint:errcheck
		cur = obj[name]
		if indexed {
			app = strings.TrimSuffix(app, "]")
			list, _ := cur.([]any) //nolint:errcheck
			cur = nil
			for _, e := range list {
				if a, _ := e.(map[string]any); a["name"] == app { //nolint:errcheck
					cur = a
				}
			}
		}
	}
	raw, _ := json.Marshal(withoutSecrets(cur)) //nolint:errcheck
	return raw
}

// withoutSecrets drops keys config gen makes fresh on every run.
func withoutSecrets(v any) any {
	obj, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(obj))
	for k, e := range obj {
		if !secretConfigSeg(k) {
			out[k] = withoutSecrets(e)
		}
	}
	return out
}

// configPathCopy sets path as a runtime setter would. dmsg.sessions_count has its own setter
// since it mirrors the primary deployment.
func configPathCopy(conf, want *visorconfig.V1, path string) error {
	if path == "dmsg.sessions_count" {
		setSessionsCount(conf.Dmsg, want.Dmsg.Primary().SessionsCount)
		return nil
	}
	tgt, err := resolveConfigTarget(reflect.ValueOf(conf).Elem(), path)
	if err != nil {
		return err
	}
	src, err := resolveConfigTarget(reflect.ValueOf(want).Elem(), path)
	if err != nil {
		tgt.set(reflect.Zero(tgt.typ))
		return nil
	}
	tgt.set(src.get())
	return nil
}
