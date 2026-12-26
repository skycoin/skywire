// Package visor pkg/visor/config_secrets.go c3-vis-core
package visor

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
)

// configSecretRe matches the line of a secret field in an indented config, at
// any depth. configSecretFields lists the same names.
var (
	configSecretRe      = regexp.MustCompile(`(?m)^ +"(?:sk|tps_sk|route_setup_sk|survey_client_sk|secret|secret_key|password|hash_key|block_key)": "(?:[^"\\]|\\.)*",?\n`)
	configCommaBeforeRe = regexp.MustCompile(`,(\n *[}\]])`)
	configSecretFields  = []string{"sk", "tps_sk", "route_setup_sk", "survey_client_sk", "secret", "secret_key", "password", "hash_key", "block_key"}
)

var errConfigSecretUnmatched = errors.New("a list entry with a hidden secret was changed while entries were added or removed; make the two changes in separate saves")

// redactSecrets drops the lines that hold secrets from an indented config. An
// empty string would not decode as a key, while an absent one does.
func redactSecrets(config []byte) []byte {
	return configCommaBeforeRe.ReplaceAll(configSecretRe.ReplaceAll(config, nil), []byte("$1"))
}

// restoreSecrets puts back into edited the secrets that redactSecrets hid from
// its author, and reports whether there were any. A null removes a secret.
func restoreSecrets(edited, running []byte) ([]byte, bool, error) {
	newConfig, err := configTree(edited)
	if err != nil {
		return nil, false, err
	}
	oldConfig, err := configTree(running)
	if err != nil {
		return nil, false, err
	}
	restored, err := secretsCopy(newConfig, oldConfig)
	if err != nil || !restored {
		return edited, false, err
	}
	out, err := json.Marshal(newConfig)
	return out, true, err
}

func configTree(config []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(config))
	dec.UseNumber()
	var tree any
	err := dec.Decode(&tree)
	return tree, err
}

func secretsCopy(dst, src any) (copied bool, err error) {
	switch to := dst.(type) {
	case map[string]any:
		from, ok := src.(map[string]any)
		if !ok {
			return false, nil
		}
		for _, name := range configSecretFields {
			secret, _ := from[name].(string)
			if _, given := to[name]; !given && secret != "" {
				to[name] = secret
				copied = true
			}
		}
		for name, value := range to {
			more, err := secretsCopy(value, from[name])
			if err != nil {
				return false, err
			}
			copied = copied || more
		}
	case []any:
		from, ok := src.([]any)
		if !ok {
			return false, nil
		}
		return secretsCopyList(to, from)
	}
	return copied, nil
}

// secretsCopyList pairs entries that are alike apart from their secrets, and
// the changed ones by position when the list kept its length.
func secretsCopyList(to, from []any) (copied bool, err error) {
	used := make([]bool, len(from))
	var changed []int
	for i, entry := range to {
		match := -1
		for j := range from {
			if !used[j] && reflect.DeepEqual(secretsRemoved(entry), secretsRemoved(from[j])) {
				match = j
				break
			}
		}
		if match < 0 {
			changed = append(changed, i)
			continue
		}
		used[match] = true
		more, err := secretsCopy(entry, from[match])
		if err != nil {
			return false, err
		}
		copied = copied || more
	}
	for _, i := range changed {
		if len(to) != len(from) || used[i] {
			for j := range from {
				if !used[j] && !reflect.DeepEqual(from[j], secretsRemoved(from[j])) {
					return false, errConfigSecretUnmatched
				}
			}
			continue
		}
		more, err := secretsCopy(to[i], from[i])
		if err != nil {
			return false, err
		}
		copied = copied || more
	}
	return copied, nil
}

// secretsRemoved is a copy of tree without its secret fields.
func secretsRemoved(tree any) any {
	switch node := tree.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for name, value := range node {
			out[name] = secretsRemoved(value)
		}
		for _, name := range configSecretFields {
			if _, text := out[name].(string); text {
				delete(out, name)
			}
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, value := range node {
			out[i] = secretsRemoved(value)
		}
		return out
	}
	return tree
}
