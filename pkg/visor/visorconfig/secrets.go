// Package visorconfig pkg/visor/visorconfig/secrets.go c3-vis-core
package visorconfig

// SecretFields names the JSON fields of a config that hold secrets, at any depth.
var SecretFields = []string{"sk", "tps_sk", "route_setup_sk", "survey_client_sk", "secret", "secret_key", "password", "hash_key", "block_key"}

// SecretsDelete removes the secret fields from a decoded config, at any depth.
func SecretsDelete(tree any) {
	switch node := tree.(type) {
	case map[string]any:
		for _, name := range SecretFields {
			delete(node, name)
		}
		for _, value := range node {
			SecretsDelete(value)
		}
	case []any:
		for _, value := range node {
			SecretsDelete(value)
		}
	}
}
