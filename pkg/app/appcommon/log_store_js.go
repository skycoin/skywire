//go:build js

// Package appcommon pkg/app/appcommon/log_store_js.go c2-vis-appsvc
package appcommon

import "fmt"

// newProcLogStore keeps app logs in memory, since bbolt does not compile for js/wasm.
func newProcLogStore(_ ProcConfig) (LogStore, error) {
	return newMemLogStore(), nil
}

// LogStoreFileOpen fails here: a browser visor keeps app logs only in memory,
// and they go with the app.
func LogStoreFileOpen(_, appName string) (LogStore, error) {
	return nil, fmt.Errorf("the logs of %s ended with it: a browser visor keeps no log file", appName)
}
