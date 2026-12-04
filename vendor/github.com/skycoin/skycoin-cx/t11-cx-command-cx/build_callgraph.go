package cx

import (
	"fmt"
	"strings"

	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// buildCallGraphReport returns a warning for each call of image that closes
// a cycle of calls, decision D144, and whether there is one. With refuse
// each is an error instead. A program without a cycle gets its deepest call
// chain and the stack it needs instead, unless quiet is set.
func buildCallGraphReport(image *ir.Image, quiet bool, refuse bool) (string, bool) {
	var report strings.Builder
	graph := ir.CallGraphBuild(image)
	severity := "warning"
	if refuse {
		severity = "error"
	}
	seen := map[string]bool{}
	for _, site := range graph.CallGraphCycleCalls {
		where := string(image.ImageFuncNames[site.CallSiteCaller])
		if line, found := ir.LineAt(image, site.CallSiteCaller, site.CallSitePc); found {
			where = fmt.Sprintf("%s:%d", image.ImageFileNames[line.LineFile], line.LineNumber)
		}
		message := fmt.Sprintf("cx build: %s: %s: recursive call of %s from %s, the call depth of this program is not known at build time\n",
			severity, where, image.ImageFuncNames[site.CallSiteCallee], image.ImageFuncNames[site.CallSiteCaller])
		if !seen[message] {
			seen[message] = true
			report.WriteString(message)
		}
	}
	recursive := len(graph.CallGraphCycleCalls) > 0
	if quiet || !graph.CallGraphBounded || len(graph.CallGraphChain) == 0 {
		return report.String(), recursive
	}
	names := make([]string, len(graph.CallGraphChain))
	for i, id := range graph.CallGraphChain {
		names[i] = string(image.ImageFuncNames[id])
	}
	fmt.Fprintf(&report, "cx build: call depth %d (%s), stack %d of %d bytes\n",
		graph.CallGraphDepth, strings.Join(names, " -> "), graph.CallGraphStack, image.ImageStackSize)
	return report.String(), recursive
}
