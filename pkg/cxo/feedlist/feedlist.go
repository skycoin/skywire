// Package feedlist pkg/cxo/feedlist/feedlist.go c2-net-cxo
//
// The list of CXO feeds a visor publishes, as its landing page and its API show it.
package feedlist

// Entry describes one CXO TreeStore feed that subscribers reach over DMSG.
type Entry struct {
	Name        string `json:"name"`
	DmsgPort    uint16 `json:"dmsg_port"`
	Description string `json:"description,omitempty"`
	System      bool   `json:"system,omitempty"`
}
