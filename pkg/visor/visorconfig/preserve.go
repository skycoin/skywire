// Package visorconfig pkg/visor/visorconfig/preserve.go c3-vis-core
// Keeps unknown keys across config read-modify-write, or an older build would erase newer
// settings. flush reads the file at write time and re-attaches them.
package visorconfig

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// retiredKeys are dot paths a migration renames away, or switches that no longer do
// anything. They must NOT be preserved.
var retiredKeys = map[string]struct{}{
	// config_compat.go's V1.UnmarshalJSON reads the legacy "dmsgpty"
	// block into V1.Pty; marshaling always emits the canonical "pty".
	"dmsgpty": {},
	// The RSN-oracle 2-hop route path is always on.
	"routing.enable_rsn_oracle_routes": {},
}

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeOf((*interface{ UnmarshalText([]byte) error })(nil)).Elem()
)

// captureUnknown returns the parts of raw that type t has no field for, at every level, or
// nil if t models it all.
func captureUnknown(raw []byte, t reflect.Type) any {
	if t == nil {
		return nil
	}
	return residueOf(raw, t, "")
}

// residueOf walks a JSON value against a Go type, returning nil, a map or slice, or
// json.RawMessage leaves holding unknown subtrees verbatim.
func residueOf(raw json.RawMessage, t reflect.Type, path string) any {
	t = derefType(t)
	switch firstByte(raw) {
	case '{':
		return objectResidue(raw, t, path)
	case '[':
		return arrayResidue(raw, t, path)
	default:
		// Scalars have no keys to lose.
		return nil
	}
}

func objectResidue(raw json.RawMessage, t reflect.Type, path string) any {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}

	switch {
	case t.Kind() == reflect.Struct:
		fields := jsonFields(t)
		out := make(map[string]any, len(obj))
		for key, val := range obj {
			sub := join(path, key)
			ft, known := fields[key]
			if !known {
				ft, known = fields[strings.ToLower(key)]
			}
			if !known {
				if _, retired := retiredKeys[sub]; retired {
					continue
				}
				out[key] = val
				continue
			}
			if isOpaque(ft) {
				continue
			}
			if child := residueOf(val, ft, sub); child != nil {
				out[key] = child
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out

	case t.Kind() == reflect.Map && t.Key().Kind() == reflect.String:
		// Every key of a map is modeled by definition; only the values
		// can hide unknown fields.
		et := t.Elem()
		if isOpaque(derefType(et)) {
			return nil
		}
		out := make(map[string]any, len(obj))
		for key, val := range obj {
			if child := residueOf(val, et, join(path, key)); child != nil {
				out[key] = child
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out

	default:
		// A JSON object against a type that is not a struct or string-keyed map has no names to
		// compare, so leave it to the marshaler.
		return nil
	}
}

func arrayResidue(raw json.RawMessage, t reflect.Type, path string) any {
	if k := t.Kind(); k != reflect.Slice && k != reflect.Array {
		return nil
	}
	et := t.Elem()
	if isOpaque(derefType(et)) {
		return nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil
	}
	out := make([]any, len(arr))
	found := false
	for i, val := range arr {
		if child := residueOf(val, et, path+"[]"); child != nil {
			out[i] = child
			found = true
		}
	}
	if !found {
		return nil
	}
	return out
}

// UnknownKeysCarry returns marshaled, a V1 config as JSON, with the keys of
// prior that V1 has no field for. The result is compact JSON.
func UnknownKeysCarry(prior, marshaled []byte) ([]byte, error) {
	return mergeUnknown(marshaled, captureUnknown(prior, reflect.TypeFor[*V1]()))
}

// mergeUnknown re-attaches residue to marshaled JSON. Known keys keep order and bytes, and
// residue keys are appended sorted. A nil residue changes nothing.
func mergeUnknown(marshaled []byte, residue any) ([]byte, error) {
	if residue == nil {
		return marshaled, nil
	}
	var buf bytes.Buffer
	if err := writeMerged(&buf, marshaled, residue); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeMerged(buf *bytes.Buffer, val json.RawMessage, residue any) error {
	switch res := residue.(type) {
	case map[string]any:
		return writeMergedObject(buf, val, res)
	case []any:
		return writeMergedArray(buf, val, res)
	default:
		buf.Write(val)
		return nil
	}
}

func writeMergedObject(buf *bytes.Buffer, val json.RawMessage, res map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(val))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		// The field no longer marshals as an object; its residue no
		// longer has anywhere to attach. Drop it rather than guess.
		buf.Write(val)
		return nil //nolint:nilerr // shape change is not an error, just a dropped residue
	}

	used := make(map[string]bool, len(res))
	buf.WriteByte('{')
	first := true
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := kt.(string)
		var sub json.RawMessage
		if err := dec.Decode(&sub); err != nil {
			return err
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		if err := writeKey(buf, key); err != nil {
			return err
		}
		child, ok := res[key]
		if !ok {
			buf.Write(sub)
			continue
		}
		used[key] = true
		// A key in both means the struct models it (a case-insensitive match, say), so the struct
		// wins. Only nested residue descends.
		switch child.(type) {
		case map[string]any, []any:
			if err := writeMerged(buf, sub, child); err != nil {
				return err
			}
		default:
			buf.Write(sub)
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}

	leftover := make([]string, 0, len(res))
	for key, child := range res {
		if used[key] {
			continue
		}
		// Only whole-subtree residue can be appended. Nested residue whose parent key vanished has
		// nothing to attach to.
		if _, ok := child.(json.RawMessage); ok {
			leftover = append(leftover, key)
		}
	}
	slices.Sort(leftover)
	for _, key := range leftover {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		if err := writeKey(buf, key); err != nil {
			return err
		}
		buf.Write(res[key].(json.RawMessage)) //nolint:forcetypeassert // filtered above
	}
	buf.WriteByte('}')
	return nil
}

func writeMergedArray(buf *bytes.Buffer, val json.RawMessage, res []any) error {
	var arr []json.RawMessage
	if err := json.Unmarshal(val, &arr); err != nil || len(arr) != len(res) {
		// Resized (or no longer an array): re-attaching by index could
		// graft a key onto the wrong element. Drop the residue.
		buf.Write(val)
		return nil //nolint:nilerr // length change is not an error, just a dropped residue
	}
	buf.WriteByte('[')
	for i, el := range arr {
		if i > 0 {
			buf.WriteByte(',')
		}
		if res[i] == nil {
			buf.Write(el)
			continue
		}
		if err := writeMerged(buf, el, res[i]); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}

// writeKey emits a JSON key through json.Marshal, so known keys round-trip byte for byte.
func writeKey(buf *bytes.Buffer, key string) error {
	b, err := json.Marshal(key)
	if err != nil {
		return err
	}
	buf.Write(b)
	buf.WriteByte(':')
	return nil
}

// jsonFields maps the JSON names a struct accepts to Go types, flattening embedded structs
// and adding lowercase aliases, as encoding/json matches.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	out := make(map[string]reflect.Type)
	collectFields(t, out)
	return out
}

func collectFields(t reflect.Type, out map[string]reflect.Type) {
	t = derefType(t)
	if t.Kind() != reflect.Struct {
		return
	}
	for f := range t.Fields() {
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" && derefType(f.Type).Kind() == reflect.Struct {
			// An embedded struct without a name has its fields promoted into this object.
			collectFields(f.Type, out)
			continue
		}
		if f.PkgPath != "" {
			// Unexported and not embedded: invisible to encoding/json.
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = f.Type
		if lower := strings.ToLower(name); lower != name {
			if _, exists := out[lower]; !exists {
				out[lower] = f.Type
			}
		}
	}
}

// isOpaque reports whether a type decodes itself, so a field-name walk would take its
// encoding for unknown keys.
func isOpaque(t reflect.Type) bool {
	pt := reflect.PointerTo(t)
	return t.Implements(jsonUnmarshalerType) || pt.Implements(jsonUnmarshalerType) ||
		t.Implements(textUnmarshalerType) || pt.Implements(textUnmarshalerType)
}

func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func firstByte(raw json.RawMessage) byte {
	for _, c := range raw {
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			return c
		}
	}
	return 0
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}
