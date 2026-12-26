package visor

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

//nolint:gosec // made up secrets
const configWithSecrets = `{
  "sk": "aa",
  "transport": {
    "port": 1,
    "tps_sk": "bb"
  },
  "resolvers": [
    {
      "name": "one",
      "secret_key": "c1"
    },
    {
      "name": "two",
      "secret_key": "c2"
    },
    {
      "name": "three"
    }
  ],
  "hypervisor": {
    "vnc": {
      "password": "p\"w,\n  }"
    }
  }
}`

func TestSecretsHiddenAndRestored(t *testing.T) {
	config := []byte(configWithSecrets)
	shown := string(redactSecrets(config))
	require.True(t, json.Valid([]byte(shown)), shown)
	for _, secret := range []string{`"aa"`, `"bb"`, `"c1"`, `"c2"`, `p\"w`} {
		require.NotContains(t, shown, secret)
	}

	back, restored, err := restoreSecrets([]byte(shown), config)
	require.NoError(t, err)
	require.True(t, restored)
	require.JSONEq(t, configWithSecrets, string(back))

	for name, edit := range map[string]struct{ old, now, want, not string }{
		"entry removed":          {"{\n      \"name\": \"one\"\n    },", "", `"name":"two","secret_key":"c2"`, "c1"},
		"entry changed":          {`"one"`, `"uno"`, `"name":"uno","secret_key":"c1"`, "null"},
		"secret set":             {`"port": 1`, `"port": 1, "tps_sk": "new"`, `"tps_sk":"new"`, "bb"},
		"secret removed":         {`"port": 1`, `"port": 1, "tps_sk": null`, `"tps_sk":null`, "bb"},
		"entry without a secret": {"{\n      \"name\": \"three\"\n    }", `{"name": "four"}`, `{"name":"four"}`, "three"},
	} {
		t.Run(name, func(t *testing.T) {
			edited := strings.Replace(shown, edit.old, edit.now, 1)
			require.NotEqual(t, shown, edited)
			back, _, err := restoreSecrets([]byte(edited), config)
			require.NoError(t, err)
			require.Contains(t, string(back), edit.want)
			require.NotContains(t, string(back), edit.not)
		})
	}

	both := strings.Replace(strings.Replace(shown, `"one"`, `"uno"`, 1), "[\n", "[\n{\"name\": \"zero\"},", 1)
	_, _, err = restoreSecrets([]byte(both), config)
	require.ErrorIs(t, err, errConfigSecretUnmatched)
}

// TestConfigSecretFieldsCoverConfig fails when a config type gains a secret
// key that the config view would show.
func TestConfigSecretFieldsCoverConfig(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(typ reflect.Type)
	walk = func(typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Array:
			walk(typ.Elem())
		case reflect.Struct:
			if seen[typ] {
				return
			}
			seen[typ] = true
			for i := range typ.NumField() {
				field := typ.Field(i)
				name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				secret := strings.HasSuffix(field.Type.String(), "cipher.SecKey") || strings.HasSuffix(name, "_sk") ||
					strings.Contains(name, "secret") || strings.Contains(name, "password")
				if secret && name != "-" && field.Type.Kind() != reflect.Bool {
					require.Contains(t, configSecretFields, name, "%s.%s", typ, field.Name)
				}
				walk(field.Type)
			}
		}
	}
	walk(reflect.TypeFor[visorconfig.V1]())
	for _, name := range configSecretFields {
		require.True(t, configSecretRe.MatchString("  \""+name+"\": \"x\"\n"), name)
	}
}
