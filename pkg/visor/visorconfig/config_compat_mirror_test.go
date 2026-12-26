// Package visorconfig pkg/visor/visorconfig/config_compat_mirror_test.go c3-vis-core
// — holds the v1JSON unmarshal mirror to V1's JSON-tagged field set.
package visorconfig

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// jsonTags collects the json key of every tagged field on a struct
// type, skipping "-" and untagged fields (V1's mutex).
func jsonTags(t *testing.T, typ reflect.Type) map[string]bool {
	t.Helper()
	tags := make(map[string]bool)
	for field := range typ.Fields() {
		tag := field.Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		if name, _, found := strings.Cut(tag, ","); found {
			tag = name
		}
		tags[tag] = true
	}
	return tags
}

// TestV1JSONMirrorsEveryTaggedField checks that v1JSON mirrors V1. A field missing from it
// is silently dropped on every load, as `wisp` once was.
func TestV1JSONMirrorsEveryTaggedField(t *testing.T) {
	want := jsonTags(t, reflect.TypeFor[V1]())
	got := jsonTags(t, reflect.TypeFor[v1JSON]())

	for tag := range want {
		if !got[tag] {
			t.Errorf("v1JSON is missing V1's %q field — it will be dropped on load", tag)
		}
	}
	for tag := range got {
		if !want[tag] && tag != "dmsgpty" {
			t.Errorf("v1JSON has %q, which V1 does not — it will never be written", tag)
		}
	}
}

// TestWispSurvivesUnmarshal checks that a wisp section populates V1.Wisp. The old enable and
// port keys are ignored.
func TestWispSurvivesUnmarshal(t *testing.T) {
	const raw = `{"wisp": {"enable": true, "port": 6001, "upstream_socks": "127.0.0.1:1081"}}`
	var v V1
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if v.Wisp == nil {
		t.Fatal("V1.Wisp was nil; the wisp section was dropped on load")
	}
	if v.Wisp.UpstreamSOCKS != "127.0.0.1:1081" {
		t.Errorf("Wisp.UpstreamSOCKS = %q, want 127.0.0.1:1081", v.Wisp.UpstreamSOCKS)
	}
}

// TestV1UnmarshalCopiesEverySectionBack checks that every pointer or slice section is copied
// back to V1, which the tag test cannot see.
func TestV1UnmarshalCopiesEverySectionBack(t *testing.T) {
	var in V1
	rv := reflect.ValueOf(&in).Elem()
	typ := rv.Type()
	var checked []int
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		tag := f.Tag.Get("json")
		if f.Anonymous || tag == "" || tag == "-" || !f.IsExported() {
			continue
		}
		switch f.Type.Kind() {
		case reflect.Pointer:
			rv.Field(i).Set(reflect.New(f.Type.Elem()))
		case reflect.Slice:
			rv.Field(i).Set(reflect.MakeSlice(f.Type, 1, 1))
		default:
			continue
		}
		// A section whose empty value encodes as null (DmsgConfig with no
		// deployment) legitimately loads back as nil.
		if b, err := json.Marshal(rv.Field(i).Interface()); err != nil || string(b) == "null" {
			continue
		}
		checked = append(checked, i)
	}
	raw, err := json.Marshal(&in)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var out V1
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	ov := reflect.ValueOf(&out).Elem()
	for _, i := range checked {
		if ov.Field(i).IsNil() {
			t.Errorf("V1.%s was set but came back nil: V1.UnmarshalJSON does not copy it back from v1JSON", typ.Field(i).Name)
		}
	}
	if len(checked) < 10 {
		t.Fatalf("only %d sections checked; the reflection walk is not seeing V1's fields", len(checked))
	}
}

// The folded dmsg server's wss_domain_suffix survives a load and save of the
// whole visor config.
func TestV1KeepsDmsgServerWSSDomainSuffix(t *testing.T) {
	raw := []byte(`{"dmsg":{"discovery":"dmsg://0208f9b6b6bd2fcf9c6ac1fa8a7bde5b5ad3a3e2d2f0f8a4d7e0c1b2a3d4e5f6a7:80",` +
		`"server":{"enabled":true,"public_address":"203.0.113.7:8080","wss_domain_suffix":"dmsg.example.net"}}}`)
	var v V1
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v.Dmsg == nil || v.Dmsg.Server == nil || v.Dmsg.Server.WSSDomainSuffix != "dmsg.example.net" {
		t.Fatalf("wss_domain_suffix lost on load: %+v", v.Dmsg)
	}
	out, err := json.Marshal(&v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"wss_domain_suffix":"dmsg.example.net"`) {
		t.Fatalf("wss_domain_suffix lost on save: %s", out)
	}
}
