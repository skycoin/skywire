// Package statutil pkg/cxo/skyobject/statutil/statutil.go c2-net-cxo
package statutil

import (
	"fmt"
	"strings"
)

// Volume is the size of one or many objects in bytes.
type Volume uint32

var units = [...]string{
	"", "k", "M", "G", "T", "P", "E", "Z", "Y",
}

// String returns the Volume in readable form, with prefixes of 1024.
func (v Volume) String() (s string) {

	fv := float64(v)

	var i int
	for ; fv >= 1024.0; i++ {
		fv /= 1024.0
	}

	s = fmt.Sprintf("%.2f", fv)
	s = strings.TrimRight(s, "0") // remove trailing zeroes (x.10, x.00)
	s = strings.TrimRight(s, ".") // remove trailing dot (x.)
	s += units[i] + "B"           //

	return
}

// An Amount represents amount of
// items. The Amount based on uint32
type Amount uint32

// String returns the Amount in readable form, with prefixes of 1000.
func (a Amount) String() (s string) {

	fa := float64(a)

	var i int
	for ; fa >= 1000.0; i++ {
		fa /= 1000.0
	}

	s = fmt.Sprintf("%.2f", fa)
	s = strings.TrimRight(s, "0") // remove trailing zeroes (x.10, x.00)
	s = strings.TrimRight(s, ".") // remove trailing dot (x.)
	s += units[i]                 //

	return
}
