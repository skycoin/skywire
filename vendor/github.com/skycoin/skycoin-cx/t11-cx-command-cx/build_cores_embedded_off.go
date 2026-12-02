//go:build !cxcoresembedded

package cx

// buildCoresArchive returns nil without the cxcoresembedded tag, so cx build
// finds its cores next to cx or in the cache of cx cores.
func buildCoresArchive() []byte {
	return nil
}
