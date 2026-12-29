//go:build cxcore && !cxcorelibrarynet

package runstate

// NetSource is empty in a core built without cxcorelibrarynet, which links
// no socket code.
type NetSource = struct{}
