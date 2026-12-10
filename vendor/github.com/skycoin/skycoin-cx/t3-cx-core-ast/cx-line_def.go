package ast

import stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"

// CXLine is the source position of the expressions after it. LineSourceIndex
// counts from 1, a LineColumn of 0 is unknown, and LineSourceTextGid is the
// text of the line in the string pool.
type CXLine struct {
	FileName          SourceFileGid
	LineSourceIndex   int
	LineColumn        int
	LineSourceTextGid stringpool.StringGid
}
