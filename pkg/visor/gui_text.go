//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/gui_text.go c3-vis-core
package visor

import (
	"sync"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

var trayCatalog = ui2.NewCatalog(ui2.Translations())

var trayLang = sync.OnceValue(func() string { return ui2.PickLang("", systemLangs()) })

// trayText is the text of key in the tray menu, in the language of the system.
func trayText(key string) string { return trayCatalog.Get(trayLang(), "tray."+key) }
